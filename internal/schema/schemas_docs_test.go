package schema

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDocsSchemas_ValidJSONAndHeaders(t *testing.T) {
	dir := filepath.Join("..", "..", "docs", "schemas")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read docs/schemas: %v", err)
	}
	count := 0
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		count++
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("%s invalid JSON: %v", e.Name(), err)
		}
		if e.Name() == "openapi.v1.json" {
			if doc["openapi"] != "3.1.0" {
				t.Fatalf("openapi.v1.json expected openapi 3.1.0, got %v", doc["openapi"])
			}
			paths, _ := doc["paths"].(map[string]any)
			if len(paths) < 20 {
				t.Fatalf("openapi.v1.json paths too sparse: %d", len(paths))
			}
		} else {
			if doc["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
				t.Fatalf("%s expected draft 2020-12 $schema, got %v", e.Name(), doc["$schema"])
			}
		}
	}
	if count < 8 {
		t.Fatalf("expected >= 8 schema JSON files in docs/schemas, got %d", count)
	}
}
