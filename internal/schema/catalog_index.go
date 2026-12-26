package schema

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var (
	catalogIDRe   = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,63}$`)
	validCatKinds = map[string]bool{"pack": true, "plugin": true, "theme": true}
)

// CatalogIndex holds a validated marrow.catalog/v1 extension store index.
type CatalogIndex struct {
	APIVersion  string         `yaml:"api_version" json:"api_version"`
	CatalogID   string         `yaml:"catalog_id" json:"catalog_id"`
	GeneratedAt string         `yaml:"generated_at" json:"generated_at"`
	Signature   *signatureSpec `yaml:"signature,omitempty" json:"signature,omitempty"`
	Entries     []CatalogEntry `yaml:"entries" json:"entries"`
}

// CatalogEntry describes one searchable pack, UI plugin, or theme pack.
type CatalogEntry struct {
	ID                    string           `yaml:"id" json:"id"`
	Kind                  string           `yaml:"kind" json:"kind"`
	Title                 string           `yaml:"title" json:"title"`
	Description           string           `yaml:"description" json:"description"`
	Publisher             string           `yaml:"publisher" json:"publisher"`
	LatestVersion         string           `yaml:"latest_version" json:"latest_version"`
	ColorSchemes          []string         `yaml:"color_schemes,omitempty" json:"color_schemes,omitempty"`
	RequestedCapabilities []string         `yaml:"requested_capabilities,omitempty" json:"requested_capabilities,omitempty"`
	Versions              []CatalogVersion `yaml:"versions" json:"versions"`
}

// CatalogVersion describes one downloadable versioned artifact in a catalog entry.
type CatalogVersion struct {
	Version      string `yaml:"version" json:"version"`
	DownloadURL  string `yaml:"download_url" json:"download_url"`
	BundleDigest string `yaml:"bundle_digest" json:"bundle_digest"`
	KeyID        string `yaml:"key_id,omitempty" json:"key_id,omitempty"`
}

// LoadCatalogIndex strictly decodes and validates a marrow.catalog/v1 YAML or JSON index.
func LoadCatalogIndex(raw []byte, opts LintOptions) (CatalogIndex, []Diagnostic) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return CatalogIndex{}, []Diagnostic{newError("CATALOG_EMPTY", "catalog", "catalog_index", "Catalog index is empty.", "Provide a marrow.catalog/v1 document.", nil)}
	}
	var idx CatalogIndex
	diags := decodeYAMLStrict("catalog", raw, &idx, false)
	if hasBlockingParseError(diags) {
		return CatalogIndex{}, diags
	}
	add := func(code, path, msg, hint string) {
		diags = append(diags, newError(code, path, "catalog_index", msg, hint, nil))
	}
	if idx.APIVersion != "marrow.catalog/v1" {
		add("CATALOG_INVALID_API_VERSION", "catalog:api_version", fmt.Sprintf("Invalid api_version %q.", idx.APIVersion), "Set api_version to marrow.catalog/v1.")
	}
	if !catalogIDRe.MatchString(idx.CatalogID) {
		add("CATALOG_INVALID_ID", "catalog:catalog_id", fmt.Sprintf("Invalid catalog_id %q.", idx.CatalogID), "Use lowercase identifier matching ^[a-z][a-z0-9._-]{1,63}$.")
	}
	if strings.TrimSpace(idx.GeneratedAt) == "" {
		add("CATALOG_MISSING_GENERATED_AT", "catalog:generated_at", "generated_at is required.", "Set an RFC3339 timestamp.")
	}
	if idx.Signature != nil || opts.RequirePubKeys {
		diags = append(diags, verifyOptionalSignature("catalog", raw, idx.Signature, opts, "CATALOG")...)
	}
	seen := make(map[string]bool, len(idx.Entries))
	for i, ent := range idx.Entries {
		p := fmt.Sprintf("catalog:entries[%d]", i)
		key := ent.Kind + ":" + ent.ID
		if strings.TrimSpace(ent.ID) == "" || seen[key] {
			add("CATALOG_INVALID_ENTRY_ID", p+".id", fmt.Sprintf("Entry id %q is empty or duplicated.", ent.ID), "Use unique ids per kind.")
		}
		seen[key] = true
		if !validCatKinds[ent.Kind] {
			add("CATALOG_INVALID_KIND", p+".kind", fmt.Sprintf("Invalid entry kind %q.", ent.Kind), "Use pack, plugin, or theme.")
		}
		if strings.TrimSpace(ent.Title) == "" || strings.TrimSpace(ent.Publisher) == "" {
			add("CATALOG_MISSING_METADATA", p, "Entry requires title and publisher.", "Set title and publisher.")
		}
		if !semverRe.MatchString(ent.LatestVersion) {
			add("CATALOG_INVALID_VERSION", p+".latest_version", fmt.Sprintf("Invalid SemVer %q.", ent.LatestVersion), "Use MAJOR.MINOR.PATCH.")
		}
		if len(ent.Versions) == 0 {
			add("CATALOG_EMPTY_VERSIONS", p+".versions", "Entry requires at least one version.", "Add one or more versions.")
		}
		for j, ver := range ent.Versions {
			vp := fmt.Sprintf("%s.versions[%d]", p, j)
			if !semverRe.MatchString(ver.Version) {
				add("CATALOG_INVALID_VERSION", vp+".version", fmt.Sprintf("Invalid SemVer %q.", ver.Version), "Use MAJOR.MINOR.PATCH.")
			}
			if !strings.HasPrefix(ver.DownloadURL, "https://") && !strings.HasPrefix(ver.DownloadURL, "oci://") {
				add("CATALOG_INVALID_URL", vp+".download_url", fmt.Sprintf("Unsupported download_url %q.", ver.DownloadURL), "Use https:// or oci:// URL.")
			}
			if !sha256DigestRe.MatchString(ver.BundleDigest) {
				add("CATALOG_INVALID_DIGEST", vp+".bundle_digest", fmt.Sprintf("Invalid bundle_digest %q.", ver.BundleDigest), "Use sha256:<64 hex chars>.")
			}
		}
	}
	if len(diags) > 0 {
		return CatalogIndex{}, diags
	}
	if idx.Entries == nil {
		idx.Entries = []CatalogEntry{}
	}
	return idx, nil
}

// SearchCatalog filters catalog entries by case-insensitive query and optional kind.
func SearchCatalog(idx CatalogIndex, query, kindFilter string) []CatalogEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	kf := strings.ToLower(strings.TrimSpace(kindFilter))
	out := make([]CatalogEntry, 0, len(idx.Entries))
	for _, ent := range idx.Entries {
		if kf != "" && ent.Kind != kf {
			continue
		}
		if q != "" {
			hay := strings.ToLower(ent.ID + " " + ent.Title + " " + ent.Description + " " + ent.Publisher)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, ent)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].ID < out[j].ID
	})
	return out
}
