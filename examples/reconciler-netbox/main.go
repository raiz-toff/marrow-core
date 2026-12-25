package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/marrow-nsot/marrow/pkg/reconciler"
)

func main() {
	var (
		marrowURL        = flag.String("marrow-url", "http://127.0.0.1:8080", "Marrow server base URL")
		tokenFile        = flag.String("token-file", "", "Path to rotated PASETO v4.public workload token file")
		checkpointFile   = flag.String("checkpoint-file", "./netbox-outbox.cursor", "Path to persistent /v1/outbox cursor file")
		principalID      = flag.String("principal-id", defaultPrincipalID, "Reconciler principal identifier in Marrow")
		netboxURL        = flag.String("netbox-url", "", "NetBox v4 base URL (for example https://netbox.internal)")
		netboxTokenEnv   = flag.String("netbox-token-env", "NETBOX_API_TOKEN", "Environment variable holding the NetBox API token")
		webhookAddr      = flag.String("webhook-addr", "", "Optional listen address for NetBox POST /webhook receiver")
		webhookSecretEnv = flag.String("webhook-secret-env", "NETBOX_WEBHOOK_SECRET", "Environment variable holding the HMAC-SHA512 webhook secret")
		syncInterval     = flag.Duration("sync-interval", 5*time.Minute, "Periodic NetBox full-sync interval (0 disables periodic polling)")
		once             = flag.Bool("once", false, "Run a single SyncAll pass and exit")
	)
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if strings.TrimSpace(*tokenFile) == "" {
		fmt.Fprintln(os.Stderr, "--token-file is required")
		os.Exit(2)
	}
	if strings.TrimSpace(*netboxURL) == "" && strings.TrimSpace(*webhookAddr) == "" {
		fmt.Fprintln(os.Stderr, "provide --netbox-url, --webhook-addr, or both")
		os.Exit(2)
	}

	client, err := reconciler.NewClient(reconciler.ClientConfig{
		BaseURL: strings.TrimSpace(*marrowURL),
		Tokens:  reconciler.NewFileTokenSource(strings.TrimSpace(*tokenFile)),
	})
	if err != nil {
		logger.Error("configure marrow client failed", "err", err)
		os.Exit(1)
	}

	var nbToken string
	if envName := strings.TrimSpace(*netboxTokenEnv); envName != "" {
		nbToken = strings.TrimSpace(os.Getenv(envName))
	}

	syncer, err := NewNetBoxShadowSyncer(SyncerConfig{
		Marrow:      client,
		NetBoxURL:   strings.TrimSpace(*netboxURL),
		NetBoxToken: nbToken,
		PrincipalID: strings.TrimSpace(*principalID),
		Logger:      logger,
	})
	if err != nil {
		logger.Error("configure netbox shadow syncer failed", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if strings.TrimSpace(*netboxURL) != "" {
		rec, sErr := syncer.SyncAll(ctx)
		if sErr != nil {
			logger.Error("initial netbox sync failed", "err", sErr)
			os.Exit(1)
		}
		logger.Info("initial netbox sync completed",
			"http_status", rec.HTTPStatus,
			"snapshot_id", rec.SnapshotID,
			"partial", rec.Partial,
			"dead_lettered", syncer.DeadLetteredCount(),
		)
	}
	if *once {
		return
	}

	errCh := make(chan error, 3)
	var wg sync.WaitGroup

	if addr := strings.TrimSpace(*webhookAddr); addr != "" {
		secret := os.Getenv(strings.TrimSpace(*webhookSecretEnv))
		wh, wErr := NewWebhookHandler(syncer, []byte(secret), logger)
		if wErr != nil {
			logger.Error("configure webhook handler failed", "err", wErr)
			os.Exit(1)
		}
		mux := http.NewServeMux()
		mux.Handle("POST /webhook", wh)
		srv := &http.Server{
			Addr:              addr,
			Handler:           mux,
			ReadHeaderTimeout: 5 * time.Second,
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-ctx.Done()
			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutCtx)
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			logger.Info("listening for netbox webhooks", "addr", addr)
			if lErr := srv.ListenAndServe(); lErr != nil && !errors.Is(lErr, http.ErrServerClosed) {
				errCh <- lErr
				stop()
			}
		}()
	}

	if *syncInterval > 0 && strings.TrimSpace(*netboxURL) != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(*syncInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if rec, sErr := syncer.SyncAll(ctx); sErr != nil && ctx.Err() == nil {
						logger.Warn("periodic netbox sync failed", "err", sErr)
					} else if sErr == nil {
						logger.Info("periodic netbox sync completed", "snapshot_id", rec.SnapshotID, "partial", rec.Partial)
					}
				}
			}
		}()
	}

	checkpoints := reconciler.NewFileCheckpointStore(strings.TrimSpace(*checkpointFile))
	wg.Add(1)
	go func() {
		defer wg.Done()
		cErr := client.ConsumeOutbox(ctx, reconciler.ConsumeOptions{
			Checkpoints:  checkpoints,
			BatchLimit:   100,
			PollInterval: 2 * time.Second,
			OnResync: func(rCtx context.Context) error {
				if strings.TrimSpace(*netboxURL) == "" {
					return nil
				}
				_, rErr := syncer.SyncAll(rCtx)
				return rErr
			},
		}, syncer.HandleOutboxEvent)
		if cErr != nil && ctx.Err() == nil {
			errCh <- cErr
			stop()
		}
	}()

	wg.Wait()
	select {
	case runErr := <-errCh:
		logger.Error("daemon exited with error", "err", runErr)
		os.Exit(1)
	default:
	}
}
