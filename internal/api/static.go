package api

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	hostShellCSP      = "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; worker-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; frame-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
	workerExtCSP      = "default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'"
	iframeExtAssetCSP = "sandbox allow-scripts; default-src 'none'; script-src blob:; style-src 'unsafe-inline' blob:; img-src data: blob:; font-src data: blob:; worker-src blob:; child-src blob:; connect-src 'none'; frame-ancestors 'self'; form-action 'none'; base-uri 'none'"
	svgExtCSP         = "sandbox; default-src 'none'"
)

var (
	metaCSPTagRe    = regexp.MustCompile(`(?is)<meta\b[^>]*\bhttp-equiv\s*=\s*(?:"Content-Security-Policy"|'Content-Security-Policy'|Content-Security-Policy(?:\s|>|/))[^>]*>`)
	metaContentRe   = regexp.MustCompile(`(?is)(\bcontent\s*=\s*)(?:"([^"]*)"|'([^']*)')`)
	scriptSrcDirRe  = regexp.MustCompile(`(?i)(\bscript-src\s+)([^;]+)`)
	scriptOpenTagRe = regexp.MustCompile(`(?is)<script\b([^>]*)>`)
	nonceAttrRe     = regexp.MustCompile(`(?is)\bnonce\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'=<>` + "`" + `]+)`)
)

//go:embed all:static
var embeddedStaticFS embed.FS

func buildRootHandler(apiHandler http.Handler, extra map[string]http.Handler, overlay *Overlay) (http.Handler, error) {
	return buildRootHandlerFromFS(embeddedStaticFS, apiHandler, extra, overlay)
}

func buildRootHandlerFromFS(staticFS fs.FS, apiHandler http.Handler, extra map[string]http.Handler, overlay *Overlay) (http.Handler, error) {
	subFS, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	return buildRootHandlerFromRootFS(subFS, apiHandler, extra, overlay)
}

func buildRootHandlerFromRootFS(rootFS fs.FS, apiHandler http.Handler, extra map[string]http.Handler, overlay *Overlay) (http.Handler, error) {
	if err := validateExtraHandlers(extra); err != nil {
		return nil, err
	}
	indexBytes, err := fs.ReadFile(rootFS, "index.html")
	if err != nil {
		return nil, err
	}
	assetServer := http.FileServer(http.FS(rootFS))

	mux := http.NewServeMux()
	mux.Handle("/v1/", apiHandler)
	mux.Handle("/v1", apiHandler)
	hasCustomReadyz := false
	for pattern, h := range extra {
		trimmed := strings.TrimSpace(pattern)
		pathPart := trimmed
		if _, rest, ok := strings.Cut(trimmed, " "); ok {
			pathPart = strings.TrimSpace(rest)
		}
		if pathPart == "/readyz" {
			hasCustomReadyz = true
		}
		mux.Handle(trimmed, h)
	}
	if !hasCustomReadyz {
		mux.HandleFunc("/readyz", serveReadyz)
	}

	mux.HandleFunc("/ext/worker/", func(w http.ResponseWriter, r *http.Request) {
		servePluginAsset(w, r, overlay, "declarative_worker", "/ext/worker/")
	})
	mux.HandleFunc("/ext/iframe/", func(w http.ResponseWriter, r *http.Request) {
		servePluginAsset(w, r, overlay, "webview_iframe", "/ext/iframe/")
	})
	mux.HandleFunc("/assets/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if hasTraversalSegment(r.URL.Path) || hasTraversalSegment(r.URL.RawPath) || strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", hostShellCSP)
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", assetContentType(r.URL.Path))
		assetServer.ServeHTTP(w, r)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/readyz" || strings.HasPrefix(p, "/readyz/") || p == "/mcp" || strings.HasPrefix(p, "/mcp/") || strings.HasPrefix(p, "/ext/") || strings.HasPrefix(p, "/assets/") || hasTraversalSegment(p) || hasTraversalSegment(r.URL.RawPath) {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if p == "/" || p == "/index.html" {
			serveHostIndex(w, r, indexBytes)
			return
		}
		if strings.HasPrefix(p, "/@") {
			if len(p) > 2 && p[2] != '/' {
				serveHostIndex(w, r, indexBytes)
				return
			}
			http.NotFound(w, r)
			return
		}
		if filepath.Ext(path.Base(p)) == "" {
			serveHostIndex(w, r, indexBytes)
			return
		}
		http.NotFound(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hasTraversalSegment(r.URL.Path) || hasTraversalSegment(r.URL.RawPath) {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}

func serveReadyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}
}

func serveHostIndex(w http.ResponseWriter, r *http.Request, indexBytes []byte) {
	w.Header().Set("Content-Security-Policy", hostShellCSP)
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(indexBytes)
	}
}

func servePluginAsset(w http.ResponseWriter, r *http.Request, overlay *Overlay, tier, prefix string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if overlay == nil || hasTraversalSegment(r.URL.Path) || hasTraversalSegment(r.URL.RawPath) {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	slug, relPath, ok := strings.Cut(rest, "/")
	if !ok || slug == "" || relPath == "" || hasTraversalSegment(relPath) {
		http.NotFound(w, r)
		return
	}
	data, found := overlay.pluginAsset(tier, slug, relPath)
	if !found {
		http.NotFound(w, r)
		return
	}
	ct := assetContentType(relPath)
	ext := strings.ToLower(path.Ext(relPath))
	wasmAllowed := overlay.pluginWasmAllowed(tier, slug)
	body := data
	var csp string
	switch {
	case ext == ".svg":
		csp = svgExtCSP
	case tier == "declarative_worker":
		csp = buildWorkerExtCSP(wasmAllowed)
	case tier == "webview_iframe" && (ext == ".html" || ext == ".htm"):
		nonce, err := generateCSPNonce()
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		csp = buildIframeHTMLCSP(nonce, overlay.pluginConnectAllowlist(tier, slug), wasmAllowed)
		body = rewriteIframeHTMLNonce(data, nonce, wasmAllowed)
	default:
		csp = buildIframeExtAssetCSP(wasmAllowed)
	}
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

func generateCSPNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func formatConnectSrc(allowlist []string) string {
	var clean []string
	for _, entry := range allowlist {
		e := strings.TrimSpace(entry)
		if e == "" || strings.ContainsAny(e, ";'\"\r\n\t ") {
			continue
		}
		clean = append(clean, e)
	}
	if len(clean) == 0 {
		return "'none'"
	}
	return strings.Join(clean, " ")
}

func buildWorkerExtCSP(wasmAllowed bool) string {
	if wasmAllowed {
		return "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; connect-src 'none'; worker-src 'none'"
	}
	return workerExtCSP
}

func buildIframeExtAssetCSP(wasmAllowed bool) string {
	if wasmAllowed {
		return "sandbox allow-scripts; default-src 'none'; script-src blob: 'wasm-unsafe-eval'; style-src 'unsafe-inline' blob:; img-src data: blob:; font-src data: blob:; worker-src blob:; child-src blob:; connect-src 'none'; frame-ancestors 'self'; form-action 'none'; base-uri 'none'"
	}
	return iframeExtAssetCSP
}

func buildIframeHTMLCSP(nonce string, connectAllowlist []string, wasmAllowed bool) string {
	wasmTok := ""
	if wasmAllowed {
		wasmTok = " 'wasm-unsafe-eval'"
	}
	return "sandbox allow-scripts; default-src 'none'; script-src 'nonce-" + nonce + "' blob:" + wasmTok + "; style-src 'unsafe-inline' blob:; img-src data: blob:; font-src data: blob:; worker-src blob:; child-src blob:; connect-src " + formatConnectSrc(connectAllowlist) + "; frame-ancestors 'self'; form-action 'none'; base-uri 'none'"
}

func rewriteScriptSrcTokens(rawTokens, nonceDirective string, wasmAllowed bool) string {
	fields := strings.Fields(rawTokens)
	kept := make([]string, 0, len(fields)+2)
	hasNonce := false
	for _, tok := range fields {
		low := strings.ToLower(tok)
		if low == "'wasm-unsafe-eval'" {
			continue
		}
		if low == "'unsafe-inline'" || (strings.HasPrefix(low, "'nonce-") && strings.HasSuffix(low, "'")) {
			if !hasNonce {
				kept = append(kept, nonceDirective)
				hasNonce = true
			}
			continue
		}
		kept = append(kept, tok)
	}
	if !hasNonce {
		kept = append([]string{nonceDirective}, kept...)
	}
	if wasmAllowed {
		kept = append(kept, "'wasm-unsafe-eval'")
	}
	return strings.Join(kept, " ")
}

func rewriteIframeHTMLNonce(src []byte, nonce string, wasmAllowed bool) []byte {
	// Always work on a fresh copy so overlay.byAsset is never mutated.
	nonceDirective := "'nonce-" + nonce + "'"
	nonceAttr := `nonce="` + nonce + `"`
	out := make([]byte, len(src))
	copy(out, src)
	out = metaCSPTagRe.ReplaceAllFunc(out, func(tag []byte) []byte {
		return metaContentRe.ReplaceAllFunc(tag, func(attr []byte) []byte {
			parts := metaContentRe.FindSubmatch(attr)
			if len(parts) < 4 {
				return attr
			}
			quote := `"`
			val := parts[2]
			if len(attr) > len(parts[1]) && attr[len(parts[1])] == '\'' {
				quote = `'`
				val = parts[3]
			}
			updated := scriptSrcDirRe.ReplaceAllFunc(val, func(dir []byte) []byte {
				sub := scriptSrcDirRe.FindSubmatch(dir)
				if len(sub) < 3 {
					return dir
				}
				rewritten := rewriteScriptSrcTokens(string(sub[2]), nonceDirective, wasmAllowed)
				return append(append([]byte(nil), sub[1]...), rewritten...)
			})
			res := make([]byte, 0, len(parts[1])+len(updated)+2)
			res = append(res, parts[1]...)
			res = append(res, quote...)
			res = append(res, updated...)
			res = append(res, quote...)
			return res
		})
	})
	out = scriptOpenTagRe.ReplaceAllFunc(out, func(tag []byte) []byte {
		sub := scriptOpenTagRe.FindSubmatch(tag)
		if len(sub) < 2 {
			return tag
		}
		attrs := sub[1]
		if nonceAttrRe.Match(attrs) {
			replaced := nonceAttrRe.ReplaceAll(attrs, []byte(nonceAttr))
			res := make([]byte, 0, 8+len(replaced))
			res = append(res, "<script"...)
			res = append(res, replaced...)
			res = append(res, '>')
			return res
		}
		trimmed := strings.TrimRight(string(attrs), " \t\r\n")
		if strings.HasSuffix(trimmed, "/") {
			before := strings.TrimSuffix(trimmed, "/")
			return []byte("<script" + before + " " + nonceAttr + " />")
		}
		res := make([]byte, 0, 9+len(nonceAttr)+len(attrs))
		res = append(res, "<script "...)
		res = append(res, nonceAttr...)
		res = append(res, attrs...)
		res = append(res, '>')
		return res
	})
	return out
}

func assetContentType(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json"
	case ".wasm":
		return "application/wasm"
	case ".svg":
		return "image/svg+xml"
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func hasTraversalSegment(p string) bool {
	if strings.ContainsRune(p, '\\') || strings.ContainsRune(p, 0) || strings.Contains(strings.ToLower(p), "%2e%2e") {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}
