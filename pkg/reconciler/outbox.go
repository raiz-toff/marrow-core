package reconciler

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultOutboxLimit        = 100
	maxOutboxLimit            = 500
	defaultOutboxPollInterval = 250 * time.Millisecond
	sseScannerInitBytes       = 64 * 1024
	sseScannerMaxBytes        = 2 * 1024 * 1024
	sseSeqCheckpointPrefix    = "sse:"
)

var errSSEResynced = errors.New("outbox cursor expired and resynced")

// UnmarshalJSON decodes an OutboxEvent and maps occurred_at into CreatedAt when created_at is omitted.
func (e *OutboxEvent) UnmarshalJSON(data []byte) error {
	type plain OutboxEvent
	var wire struct {
		plain
		OccurredAt string `json:"occurred_at"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*e = OutboxEvent(wire.plain)
	if e.CreatedAt == "" && wire.OccurredAt != "" {
		e.CreatedAt = wire.OccurredAt
	}
	return nil
}

// PollOutbox fetches one batch of gapless main outbox events from GET /v1/outbox.
func (c *Client) PollOutbox(ctx context.Context, cursor string, limit int) (OutboxPage, error) {
	return c.pollOutboxWithHeaders(ctx, cursor, limit, nil)
}

func (c *Client) pollOutboxWithHeaders(ctx context.Context, cursor string, limit int, headers map[string]string) (OutboxPage, error) {
	clampedLimit := clampOutboxLimit(limit)
	q := url.Values{}
	q.Set("limit", strconv.Itoa(clampedLimit))
	if trimmed := strings.TrimSpace(cursor); trimmed != "" {
		q.Set("cursor", trimmed)
	}

	httpReq, err := c.newAuthedRequest(ctx, http.MethodGet, "/v1/outbox?"+q.Encode(), nil, headers)
	if err != nil {
		return OutboxPage{}, err
	}
	status, raw, err := c.doReadResponse(httpReq)
	if err != nil {
		return OutboxPage{}, err
	}
	if status != http.StatusOK {
		return OutboxPage{}, decodeAPIError(status, raw)
	}

	var page OutboxPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return OutboxPage{}, fmt.Errorf("decode outbox page: %w", err)
	}
	if page.Events == nil {
		page.Events = []OutboxEvent{}
	}
	return page, nil
}

// ConsumeOutbox drains catch-up pages via PollOutbox, streams live SSE frames, and checkpoints post-handler.
func (c *Client) ConsumeOutbox(ctx context.Context, opts ConsumeOptions, handler func(context.Context, OutboxEvent) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if handler == nil {
		return errors.New("outbox event handler is required")
	}

	checkpoints := opts.Checkpoints
	if checkpoints == nil {
		checkpoints = NewMemoryCheckpointStore("")
	}
	batchLimit := clampOutboxLimit(opts.BatchLimit)
	pollInterval := opts.PollInterval
	if pollInterval <= 0 {
		pollInterval = defaultOutboxPollInterval
	}

	loadedCursor, err := checkpoints.Load(ctx)
	if err != nil {
		return fmt.Errorf("load outbox checkpoint: %w", err)
	}
	pollCursor, lastOutboxSeq := unpackCheckpoint(loadedCursor)

	handleExpired := func() error {
		if opts.OnResync != nil {
			if err := opts.OnResync(ctx); err != nil {
				return err
			}
		}
		if err := checkpoints.Save(ctx, ""); err != nil {
			return fmt.Errorf("reset expired outbox checkpoint: %w", err)
		}
		pollCursor = ""
		lastOutboxSeq = 0
		return nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		// 1. Drain catch-up outbox pages before entering SSE or sleeping.
		retrySleep := false
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			var headers map[string]string
			if pollCursor == "" && lastOutboxSeq > 0 {
				headers = map[string]string{"Last-Event-ID": strconv.FormatInt(lastOutboxSeq, 10)}
			}

			page, err := c.pollOutboxWithHeaders(ctx, pollCursor, batchLimit, headers)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				var apiErr *APIError
				if errors.As(err, &apiErr) {
					if apiErr.Code == "CURSOR_EXPIRED" {
						if rErr := handleExpired(); rErr != nil {
							return rErr
						}
						continue
					}
					if !shouldRetryOutboxError(apiErr) {
						return err
					}
				}
				retrySleep = true
				break
			}

			for _, ev := range page.Events {
				if ev.OutboxSeq > 0 && lastOutboxSeq > 0 && ev.OutboxSeq <= lastOutboxSeq {
					continue
				}
				if err := handler(ctx, ev); err != nil {
					return err
				}
				if ev.OutboxSeq > lastOutboxSeq {
					lastOutboxSeq = ev.OutboxSeq
				}
			}

			nextCur := strings.TrimSpace(page.NextCursor)
			progressed := nextCur != "" && nextCur != pollCursor
			if len(page.Events) > 0 || progressed {
				saveVal := nextCur
				if saveVal == "" && lastOutboxSeq > 0 {
					saveVal = sseSeqCheckpointPrefix + strconv.FormatInt(lastOutboxSeq, 10)
				}
				if saveVal != "" {
					if err := checkpoints.Save(ctx, saveVal); err != nil {
						return fmt.Errorf("save outbox checkpoint: %w", err)
					}
				}
				if nextCur != "" {
					pollCursor = nextCur
				}
			}

			if len(page.Events) < batchLimit || !progressed {
				break
			}
		}

		if retrySleep || opts.DisableSSE {
			if err := sleepContext(ctx, jitterDuration(pollInterval)); err != nil {
				return err
			}
			continue
		}

		// 2. Open live SSE stream; fall back to jittered PollInterval + PollOutbox on disconnect or 401.
		err := c.streamOutboxSSE(ctx, &pollCursor, &lastOutboxSeq, batchLimit, checkpoints, handleExpired, handler)
		if err != nil {
			if errors.Is(err, errSSEResynced) {
				continue
			}
			return err
		}
		if err := sleepContext(ctx, jitterDuration(pollInterval)); err != nil {
			return err
		}
	}
}

func (c *Client) streamOutboxSSE(
	ctx context.Context,
	pollCursor *string,
	lastOutboxSeq *int64,
	batchLimit int,
	checkpoints CheckpointStore,
	handleExpired func() error,
	handler func(context.Context, OutboxEvent) error,
) error {
	q := url.Values{}
	q.Set("stream", "true")
	q.Set("limit", strconv.Itoa(batchLimit))
	if *pollCursor != "" {
		q.Set("cursor", *pollCursor)
	}
	headers := map[string]string{
		"Accept":        "text/event-stream",
		"Cache-Control": "no-cache",
	}
	if *lastOutboxSeq > 0 {
		headers["Last-Event-ID"] = strconv.FormatInt(*lastOutboxSeq, 10)
	}

	req, err := c.newAuthedRequest(ctx, http.MethodGet, "/v1/outbox?"+q.Encode(), nil, headers)
	if err != nil {
		// Token file rotation or transient read failure falls back to jittered poll loop.
		return nil
	}

	resp, err := c.streamClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		c.invalidateTokenCache()
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
		apiErr := decodeAPIError(resp.StatusCode, raw)
		if apiErr.Code == "CURSOR_EXPIRED" {
			if err := handleExpired(); err != nil {
				return err
			}
			return errSSEResynced
		}
		if shouldRetryOutboxError(apiErr) {
			return nil
		}
		return apiErr
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, sseScannerInitBytes), sseScannerMaxBytes)

	var (
		frameID    string
		frameEvent string
		dataLines  []string
	)
	dispatchFrame := func() error {
		if len(dataLines) == 0 {
			frameID = ""
			frameEvent = ""
			return nil
		}
		rawPayload := strings.Join(dataLines, "\n")
		curID := frameID
		curEvent := frameEvent
		frameID = ""
		frameEvent = ""
		dataLines = dataLines[:0]

		if curEvent != "" && curEvent != "outbox" {
			return nil
		}

		var ev OutboxEvent
		if err := json.Unmarshal([]byte(rawPayload), &ev); err != nil {
			return fmt.Errorf("decode sse outbox event: %w", err)
		}
		if ev.OutboxSeq == 0 && curID != "" {
			if parsedSeq, err := strconv.ParseInt(curID, 10, 64); err == nil && parsedSeq > 0 {
				ev.OutboxSeq = parsedSeq
			}
		}
		if ev.OutboxSeq > 0 && *lastOutboxSeq > 0 && ev.OutboxSeq <= *lastOutboxSeq {
			return nil
		}

		if err := handler(ctx, ev); err != nil {
			return err
		}
		if ev.OutboxSeq > *lastOutboxSeq {
			*lastOutboxSeq = ev.OutboxSeq
		}

		saveCursor := checkpointForSSEEvent(*pollCursor, []byte(rawPayload), curID, ev, *lastOutboxSeq)
		if saveCursor != "" {
			if err := checkpoints.Save(ctx, saveCursor); err != nil {
				return fmt.Errorf("save sse outbox checkpoint: %w", err)
			}
			if !strings.HasPrefix(saveCursor, sseSeqCheckpointPrefix) {
				*pollCursor = saveCursor
			}
		}
		return nil
	}

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			if err := dispatchFrame(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, val, hasColon := strings.Cut(line, ":")
		if !hasColon {
			continue
		}
		val = strings.TrimPrefix(val, " ")
		switch field {
		case "id":
			frameID = strings.TrimSpace(val)
		case "event":
			frameEvent = strings.TrimSpace(val)
		case "data":
			dataLines = append(dataLines, val)
		}
	}

	// Flush a trailing unterminated frame if the server closed immediately after data lines.
	if len(dataLines) > 0 {
		if err := dispatchFrame(); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func shouldRetryOutboxError(apiErr *APIError) bool {
	if apiErr == nil {
		return true
	}
	if apiErr.Retryable {
		return true
	}
	switch apiErr.HTTPStatus {
	case http.StatusUnauthorized, http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	}
	return apiErr.HTTPStatus >= http.StatusInternalServerError
}

func clampOutboxLimit(limit int) int {
	if limit <= 0 {
		return defaultOutboxLimit
	}
	if limit > maxOutboxLimit {
		return maxOutboxLimit
	}
	return limit
}

// jitterDuration applies uniform +-20% jitter per ADR-0003 to prevent thundering herds.
func jitterDuration(base time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	factor := 0.8 + rand.Float64()*0.4
	return time.Duration(float64(base) * factor)
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func unpackCheckpoint(saved string) (string, int64) {
	trimmed := strings.TrimSpace(saved)
	if trimmed == "" {
		return "", 0
	}
	if strings.HasPrefix(trimmed, sseSeqCheckpointPrefix) {
		rawSeq := strings.TrimPrefix(trimmed, sseSeqCheckpointPrefix)
		if seq, err := strconv.ParseInt(rawSeq, 10, 64); err == nil && seq > 0 {
			return "", seq
		}
		return "", 0
	}
	if seq, ok := extractMarrowCursorSeq(trimmed); ok {
		return trimmed, seq
	}
	return trimmed, 0
}

func extractMarrowCursorSeq(cursor string) (int64, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, false
	}
	var payload struct {
		RestoreEpoch string `json:"restore_epoch"`
		OutboxSeq    int64  `json:"outbox_seq"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.RestoreEpoch == "" {
		return 0, false
	}
	return payload.OutboxSeq, true
}

func checkpointForSSEEvent(pollCursor string, rawPayload []byte, frameID string, ev OutboxEvent, lastSeq int64) string {
	if updated, ok := advanceMarrowCursor(pollCursor, rawPayload, ev); ok {
		return updated
	}
	if frameID != "" && !isDecimalDigits(frameID) {
		return frameID
	}
	if lastSeq > 0 {
		return sseSeqCheckpointPrefix + strconv.FormatInt(lastSeq, 10)
	}
	if frameID != "" {
		return sseSeqCheckpointPrefix + frameID
	}
	return pollCursor
}

func advanceMarrowCursor(pollCursor string, rawPayload []byte, ev OutboxEvent) (string, bool) {
	if pollCursor == "" || ev.OutboxSeq <= 0 {
		return "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(pollCursor)
	if err != nil {
		return "", false
	}
	var curMap map[string]any
	if err := json.Unmarshal(decoded, &curMap); err != nil {
		return "", false
	}
	epoch, _ := curMap["restore_epoch"].(string)
	if strings.TrimSpace(epoch) == "" {
		return "", false
	}

	var extra struct {
		PartitionDate string `json:"partition_date"`
		EventIdx      *int   `json:"event_idx"`
	}
	_ = json.Unmarshal(rawPayload, &extra)
	if extra.PartitionDate != "" {
		curMap["partition_date"] = extra.PartitionDate
	}
	if extra.EventIdx != nil {
		curMap["event_idx"] = *extra.EventIdx
	}
	curMap["branch_id"] = ev.BranchID
	curMap["snapshot_seq"] = ev.SnapshotSeq
	curMap["outbox_seq"] = ev.OutboxSeq

	encodedJSON, err := json.Marshal(curMap)
	if err != nil {
		return "", false
	}
	return base64.RawURLEncoding.EncodeToString(encodedJSON), true
}

func isDecimalDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
