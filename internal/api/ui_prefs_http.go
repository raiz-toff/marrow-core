package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/schema"
	"go.yaml.in/yaml/v3"
)

const maxUIPrefsBytes = 16384

type uiPrefsPayload struct {
	ThemeID            string                    `json:"theme_id,omitempty"`
	ColorScheme        string                    `json:"color_scheme,omitempty"`
	Density            string                    `json:"density,omitempty"`
	DefaultNamespaceID string                    `json:"default_namespace_id,omitempty"`
	ViewOverrides      map[string]map[string]any `json:"view_overrides,omitempty"`
	SlotWinners        map[string]string         `json:"slot_winners,omitempty"`
}

func (s *Server) handleGetUIPrefs(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	raw, err := s.store.GetPrincipalUIPrefs(r.Context(), cap.PrincipalID)
	if !s.ok(w, err, "Load UI preferences failed.") {
		return
	}
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (s *Server) handlePutUIPrefs(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	var req uiPrefsPayload
	raw, ok := s.readStrictJSON(w, r, maxUIPrefsBytes, &req)
	if !ok {
		return
	}
	if len(raw) > maxUIPrefsBytes {
		s.errJSON(w, http.StatusRequestEntityTooLarge, "PREFS_TOO_LARGE", "UI preferences exceed 16 KiB limit.", "Reduce view_overrides size.")
		return
	}
	if req.ColorScheme != "" && req.ColorScheme != "light" && req.ColorScheme != "dark" {
		s.badReq(w, "Invalid color_scheme.", "Use light or dark.")
		return
	}
	if req.Density != "" && req.Density != "default" && req.Density != "compact" {
		s.badReq(w, "Invalid density.", "Use default or compact.")
		return
	}
	if ov := s.currentOverlay(); ov != nil {
		if ov.theme != nil && ov.theme.Locked && (req.ThemeID != "" || req.ColorScheme != "" || req.Density != "") {
			s.errJSON(w, http.StatusForbidden, "VIEW_LOCKED_BY_POLICY", "Theme settings are locked by workspace policy.", "Contact an administrator to unlock workspace/ui/theme.yaml.")
			return
		}
		if ov.views != nil {
			for kindID := range req.ViewOverrides {
				if kv, exists := ov.views.Kinds[kindID]; exists && kv.Locked {
					s.errJSON(w, http.StatusForbidden, "VIEW_LOCKED_BY_POLICY", "View override for "+kindID+" is locked by workspace policy.", "Contact an administrator to unlock this kind in workspace/ui/views.yaml.")
					return
				}
			}
		}
	}
	clean, err := json.Marshal(req)
	if err != nil {
		s.badReq(w, "Encode UI preferences failed.", "Provide a valid JSON object.")
		return
	}
	if err := s.store.PutPrincipalUIPrefs(r.Context(), cap.PrincipalID, clean); err != nil {
		var ce *kernel.ConstraintError
		if errors.As(err, &ce) && ce.Code == "PREFS_TOO_LARGE" {
			s.errJSON(w, http.StatusRequestEntityTooLarge, ce.Code, ce.Message, "Reduce preferences JSON under 16 KiB.")
			return
		}
		s.ok(w, err, "Save UI preferences failed.")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(clean)
}

func (s *Server) handleExportUIPrefs(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	target := strings.ToLower(cmpOr(strings.TrimSpace(r.URL.Query().Get("target")), "views"))
	if target != "views" && target != "theme" {
		s.badReq(w, "Invalid export target.", "Use ?target=views or ?target=theme.")
		return
	}
	raw, err := s.store.GetPrincipalUIPrefs(r.Context(), cap.PrincipalID)
	if !s.ok(w, err, "Load UI preferences failed.") {
		return
	}
	var prefs uiPrefsPayload
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &prefs); err != nil {
			s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Decode stored UI preferences failed.", "Save preferences again.", true)
			return
		}
	}
	var doc any
	if target == "theme" {
		th := schema.ThemeOverride{
			ColorScheme: prefs.ColorScheme,
			Density:     prefs.Density,
		}
		if ov := s.currentOverlay(); ov != nil && prefs.ThemeID != "" {
			for _, tp := range ov.themePacks {
				if !tp.active {
					continue
				}
				for _, ent := range tp.entries {
					if tp.id+"/"+ent.Name == prefs.ThemeID || tp.id == prefs.ThemeID || ent.Name == prefs.ThemeID {
						th.ColorScheme = ent.ColorScheme
						th.Density = ent.Density
						th.Tokens = cloneStringMap(ent.Tokens)
						break
					}
				}
			}
		}
		doc = th
	} else {
		vw := schema.ViewsOverride{Kinds: map[string]schema.KindViewOverride{}}
		for kindID, ov := range prefs.ViewOverrides {
			kv := schema.KindViewOverride{}
			if cols, ok := ov["list_columns"].([]any); ok {
				for _, c := range cols {
					if str, ok := c.(string); ok && strings.TrimSpace(str) != "" {
						kv.ListColumns = append(kv.ListColumns, str)
					}
				}
			}
			if dp, ok := ov["default_plugin"].(string); ok {
				kv.DefaultPlugin = dp
			}
			vw.Kinds[kindID] = kv
		}
		doc = vw
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "YAML export failed.", "Retry shortly.", true)
		return
	}
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}
