package schema

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/marrow-nsot/marrow/internal/kernel"
	"go.yaml.in/yaml/v3"
)

type (
	// WorkspaceBundle holds resolved topological Schema Packs, compiled BundleDDLPlan, and lockable extensions.
	WorkspaceBundle struct {
		Layers, PackOrder []string
		DDLPlan           kernel.BundleDDLPlan
		Extensions        []LockedExtension
	}
	// WorkspaceLockfile pins verified Schema Packs and UI Extensions in extensions.lock.yaml.
	WorkspaceLockfile struct {
		APIVersion string            `yaml:"api_version" json:"api_version"`
		BundleID   string            `yaml:"bundle_id,omitempty" json:"bundle_id,omitempty"`
		Extensions []LockedExtension `yaml:"extensions" json:"extensions"`
	}
	// LockedExtension records the pinned digest, signature metadata, tier, and approved capabilities for one extension.
	LockedExtension struct {
		ID                    string              `yaml:"id" json:"id"`
		Kind                  string              `yaml:"kind" json:"kind"`
		Version               string              `yaml:"version" json:"version"`
		ExecutionTier         string              `yaml:"execution_tier" json:"execution_tier"`
		Profile               string              `yaml:"profile,omitempty" json:"profile,omitempty"`
		BundleDigest          string              `yaml:"bundle_digest" json:"bundle_digest"`
		SignatureKeyID        string              `yaml:"signature_key_id,omitempty" json:"signature_key_id,omitempty"`
		SignatureDigest       string              `yaml:"signature_digest,omitempty" json:"signature_digest,omitempty"`
		SignatureVerified     bool                `yaml:"signature_verified,omitempty" json:"signature_verified,omitempty"`
		RequestedCapabilities *PluginCapabilities `yaml:"requested_capabilities,omitempty" json:"requested_capabilities,omitempty"`
		ConnectAllowlist      []string            `yaml:"connect_allowlist,omitempty" json:"connect_allowlist,omitempty"`
		MigrationOps          []string            `yaml:"migration_ops,omitempty" json:"migration_ops,omitempty"`
	}
	// SyncLockfileOptions controls fail-closed capability approval, local relocking, and read-only verification.
	SyncLockfileOptions struct{ ApproveCapabilities, Relock, CheckOnly bool }
	extCand             struct {
		ext            LockedExtension
		manifest       packManifest
		disabled, okID bool
		diags          []Diagnostic
	}
)

// ParseEd25519Keyring parses a trusted Ed25519 public keyring JSON payload up to 1 MiB.
func ParseEd25519Keyring(raw []byte) (map[string]ed25519.PublicKey, error) {
	var parsed any
	if len(raw) > maxYAMLBytes || strings.Contains(strings.ToUpper(string(raw)), "PRIVATE KEY") || json.Unmarshal(raw, &parsed) != nil || hasPrivJSON(parsed) {
		return nil, errors.New("keyring invalid, exceeds 1 MiB, or contains private key material")
	}
	obj, isObj := parsed.(map[string]any)
	ks, hasKS := obj["keys"].([]any)
	arr, isArr := pick[any](hasKS && len(obj) == 1, ks, parsed).([]any)
	for k, v := range pick(isObj && !isArr, obj, nil) {
		arr, isArr = append(arr, map[string]any{"kid": k, "public_key": v}), true
	}
	out, err := make(map[string]ed25519.PublicKey, len(arr)), pick(!isArr || len(arr) == 0, errors.New("keyring must contain at least one Ed25519 public key"), nil)
	for _, it := range arr {
		m, _ := it.(map[string]any)
		k, _ := m["kid"].(string)
		p, _ := m["public_key"].(string)
		b, okB := decodeFixedBytes(p, ed25519.PublicKeySize)
		out[k], err = ed25519.PublicKey(b), cmp.Or(err, pick(!okB || strings.TrimSpace(k) == "", errors.New("invalid or forbidden Ed25519 key entry"), nil))
	}
	return pick(err == nil, out, nil), err
}
func hasPrivJSON(v any) bool {
	a, _ := v.([]any)
	m, _ := v.(map[string]any)
	return slices.ContainsFunc(a, hasPrivJSON) || slices.ContainsFunc(slices.Collect(maps.Keys(m)), func(k string) bool {
		lk := strings.ToLower(k)
		return slices.Contains([]string{"private_key", "privatekey", "priv_key", "secret_key", "seed"}, lk) || (lk == "d" && (m["kty"] != nil || m["crv"] != nil)) || hasPrivJSON(m[k])
	})
}

// ResolveWorkspaceBundle resolves layered Schema Packs and UI Extensions, checks cross-pack references, and compiles DDL.
func ResolveWorkspaceBundle(workspaceDir, systemDir string, pubKeys map[string]ed25519.PublicKey) (WorkspaceBundle, []Diagnostic, error) {
	b, exts, active, diags, retErr := WorkspaceBundle{Layers: []string{"embedded"}, Extensions: []LockedExtension{}}, map[string]extCand{}, map[string]extCand{}, []Diagnostic(nil), error(nil)
	for i, dir := range [2]string{cmp.Or(strings.TrimSpace(systemDir), "/etc/marrow"), strings.TrimSpace(workspaceDir)} {
		fi, sErr := os.Stat(dir)
		root, eErr := filepath.EvalSymlinks(dir)
		if (i == 1 && dir == "") || (i == 0 && errors.Is(sErr, os.ErrNotExist)) {
			continue
		} else if err := cmp.Or(sErr, eErr, pick(sErr == nil && !fi.IsDir(), errors.New("not a directory"), nil)); err != nil {
			return b, nil, fmt.Errorf("layer dir %s: %w", dir, err)
		}
		b.Layers = append(b.Layers, [2]string{"system", "workspace"}[i])
		for _, cfg := range [2][3]string{{"packs", "PACK_SYMLINK_FORBIDDEN", "pack_security"}, {"plugins", "PLUGIN_SYMLINK_FORBIDDEN", "plugin_security"}} {
			sub, code, cKind := cfg[0], cfg[1], cfg[2]
			subDir, _, err := containedStat(root, filepath.Join(root, sub))
			emitIf(&diags, err != nil && !errors.Is(err, os.ErrNotExist), code, sub, cKind, "Directory escapes layer root.", "Use a contained directory.", nil)
			entries, _ := os.ReadDir(pick(err == nil, subDir, ""))
			for _, e := range entries {
				name, low := e.Name(), strings.ToLower(e.Name())
				ep, efi, rErr := containedStat(root, filepath.Join(subDir, name))
				okFile := rErr == nil && (efi.IsDir() || strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, ".yml") || (sub == "packs" && (strings.HasSuffix(low, ".tar") || strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz"))))
				if rErr != nil {
					exts[sub+":"+name] = extCand{diags: []Diagnostic{newError(code, sub+"/"+name, cKind, "Path escapes layer root.", "Keep files inside layer directory.", nil)}}
				} else if okFile && sub == "packs" {
					k, pc := loadPackCand(root, ep, name, efi.IsDir(), pubKeys)
					exts["pack:"+k] = pc
				} else if okFile {
					list, rep, lErr := LoadVerifiedPlugin(ep)
					if d := slices.Clone(rep.Diagnostics); emitIf(&d, lErr != nil || len(list) == 0, "PLUGIN_INVALID_MANIFEST", "plugins/"+name, "plugin_manifest", fmt.Sprint(cmp.Or(lErr, errors.New("empty plugin manifest"))), "Fix plugin.yaml.", nil) {
						exts["plugin:"+name] = extCand{diags: pick(lErr == nil && len(rep.Diagnostics) > 0, rep.Diagnostics, d)}
					}
					for idx, vp := range list {
						tag := fmt.Sprintf(":ui_extensions[%d]", idx)
						pDiags := pick(len(list) > 1, slices.DeleteFunc(slices.Clone(rep.Diagnostics), func(d Diagnostic) bool { return strings.Contains(d.Path, "ns[") && !strings.Contains(d.Path, tag) }), slices.Clone(rep.Diagnostics))
						emitIf(&pDiags, !vp.Disabled && vp.Tier == "webview_iframe" && vp.Profile == "profile_1", "PROFILE1_ORIGIN_REQUIRED", "plugins/"+name, "plugin_security", "Profile 1 iframe requires dedicated origin configuration.", "Use profile_2 or configure a dedicated plugin origin.", nil)
						exts["plugin:"+cmp.Or(strings.TrimSpace(vp.ID), fmt.Sprintf("%s#%d", name, idx))] = extCand{disabled: vp.Disabled, okID: IsValidPluginID(vp.ID), diags: pDiags, ext: LockedExtension{ID: vp.ID, Kind: "plugin", Version: vp.Version, ExecutionTier: vp.Tier, Profile: vp.Profile, BundleDigest: vp.BundleDigest, RequestedCapabilities: vp.RequestedCapabilities, ConnectAllowlist: vp.ConnectAllowlist}}
					}
				}
			}
		}
	}
	slices.Reverse(b.Layers)
	for _, c := range exts {
		diags, b.Extensions = append(diags, pick(!c.disabled, c.diags, nil)...), append(b.Extensions, pick(!c.disabled && c.okID && (c.ext.Kind == "pack" || len(c.diags) == 0), []LockedExtension{c.ext}, nil)...)
		maps.Copy(active, pick(!c.disabled && c.okID && c.ext.Kind == "pack", map[string]extCand{c.ext.ID: c}, nil))
	}
	ids, _, order, pDiags := evalPackGraph(active)
	for _, id := range ids {
		diags = append(diags, pDiags[id]...)
	}
	if b.PackOrder, b.Extensions = order, normExts(b.Extensions); len(order) > 0 && len(diags) == 0 {
		b.DDLPlan, diags, retErr = compileOrderedPacks(order, active, diags)
	}
	return b, finishDiags(diags), retErr
}

// CompileActivePacks prunes packs with broken cross-pack dependencies or cycles and compiles a BundleDDLPlan.
func CompileActivePacks(packPaths []string) (map[string]bool, kernel.BundleDDLPlan) {
	active := make(map[string]extCand, len(packPaths))
	for _, ep := range packPaths {
		fi, err := os.Stat(ep)
		if err == nil {
			if id, pc := loadPackCand("", ep, filepath.Base(ep), fi.IsDir(), nil); pc.okID && !pc.disabled && len(pc.diags) == 0 {
				active[id] = pc
			}
		}
	}
	for len(active) > 0 {
		_, inDeg, order, pDiags := evalPackGraph(active)
		pruned := false
		for id := range active {
			if len(pDiags[id]) > 0 || inDeg[id] > 0 {
				delete(active, id)
				pruned = true
			}
		}
		if !pruned {
			plan, cDiags, err := compileOrderedPacks(order, active, nil)
			if err != nil || len(cDiags) > 0 {
				return map[string]bool{}, kernel.BundleDDLPlan{}
			}
			valid := make(map[string]bool, len(active))
			for id := range active {
				valid[id] = true
			}
			return valid, plan
		}
	}
	return map[string]bool{}, kernel.BundleDDLPlan{}
}

func evalPackGraph(active map[string]extCand) ([]string, map[string]int, []string, map[string][]Diagnostic) {
	ids, inDeg, depsOf, decl, kinds, byPack := slices.Sorted(maps.Keys(active)), map[string]int{}, map[string][]string{}, map[string]map[string]bool{}, map[string]string{}, map[string][]Diagnostic{}
	for _, id := range ids {
		for _, k := range active[id].manifest.SchemaKinds {
			kinds[id+"."+k.Name] = pick(k.Name != "", id, "")
		}
	}
	for _, id := range ids {
		m, d := active[id].manifest, []Diagnostic(nil)
		decl[id] = map[string]bool{}
		chk := func(ok bool, fp, ck string, refs ...string) {
			for _, rawRef := range pick(ok, refs, nil) {
				c := canonKind(id, rawRef)
				rp := c[:max(strings.LastIndex(c, "."), 0)]
				_ = c == "" || emitIf(&d, rp != "" && rp != id && !decl[id][rp], "UNDECLARED_PACK_DEPENDENCY", fp, ck, fmt.Sprintf("Reference %q targets pack %q which is not declared in dependencies.", c, rp), fmt.Sprintf("Add %s to dependencies in pack.yaml.", rp), map[string]any{"pack_id": id, "referenced_kind": c, "referenced_pack": rp}) || emitIf(&d, kinds[c] == "", "UNKNOWN_REFERENCE_TARGET", fp, ck, fmt.Sprintf("Referenced Schema Kind %q does not exist in active packs.", c), "Declare the target Schema Kind or fix target_kind.", map[string]any{"pack_id": id, "referenced_kind": c})
			}
		}
		for i, dep := range m.Dependencies {
			dp, tgt, seen := fmt.Sprintf("%s:dependencies[%d]", id, i), active[dep.ID], decl[id][dep.ID]
			decl[id][dep.ID] = true
			if !emitIf(&d, !tgt.okID, "MISSING_PACK_DEPENDENCY", dp, "pack_dependency", fmt.Sprintf("Pack %q depends on %q which is not active.", id, dep.ID), fmt.Sprintf("Install or enable pack %s in the workspace.", dep.ID), map[string]any{"pack_id": id, "dependency_id": dep.ID}) {
				emitIf(&d, !satisfiesSemVer(tgt.manifest.Version, dep.VersionRange), "INCOMPATIBLE_PACK_DEPENDENCY", dp, "pack_dependency", fmt.Sprintf("Pack %q requires %s %q, but active version is %s.", id, dep.ID, dep.VersionRange, tgt.manifest.Version), fmt.Sprintf("Upgrade %s or adjust version_range in %s.", dep.ID, id), map[string]any{"pack_id": id, "dependency_id": dep.ID, "version_range": dep.VersionRange, "actual_version": tgt.manifest.Version})
				inDeg[id], depsOf[dep.ID] = inDeg[id]+pick(!seen, 1, 0), append(depsOf[dep.ID], pick(!seen, []string{id}, nil)...)
			}
		}
		for i, k := range m.SchemaKinds {
			for fn, f := range k.Fields {
				chk(f.Type == "entity_ref", fmt.Sprintf("%s:schema_kinds[%d].fields.%s.target_kind", id, i, fn), "schema_kind", f.TargetKind)
			}
		}
		for i, r := range m.RelationKinds {
			chk(true, fmt.Sprintf("%s:relation_kinds[%d]", id, i), "relation_kind", append(slices.Clone(r.FromKinds), r.ToKinds...)...)
		}
		for i, bp := range m.Blueprints {
			chk(true, fmt.Sprintf("%s:blueprints[%d]", id, i), "blueprint", append([]string{bp.RootKind}, mapSlice(bp.Emit, func(e blueprintEmitSpec) string { return e.Kind })...)...)
		}
		for i, g := range cmp.Or(m.Extensions, &extensionsSpec{}).CelGates {
			chk(true, fmt.Sprintf("%s:extensions.cel_gates[%d]", id, i), "cel_static_cost", append(slices.Clone(g.AppliesToKinds), mapSlice(g.ReverseDependencies, func(r reverseDepSpec) string { return r.Kind })...)...)
		}
		byPack[id] = d
	}
	ready, order := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return inDeg[id] > 0 }), []string(nil)
	for len(ready) > 0 {
		cur := ready[0]
		ready, order = ready[1:], append(order, cur)
		for _, nxt := range depsOf[cur] {
			inDeg[nxt]--
			ready = pick(inDeg[nxt] == 0, slices.Sorted(slices.Values(append(ready, nxt))), ready)
		}
	}
	if i := slices.IndexFunc(ids, func(id string) bool { return inDeg[id] > 0 }); i >= 0 {
		cur, seen, walk := ids[i], map[string]int{}, []string{}
		for seen[cur] == 0 {
			seen[cur], walk = len(walk)+1, append(walk, cur)
			ds := slices.DeleteFunc(slices.Clone(active[cur].manifest.Dependencies), func(d depSpec) bool { return inDeg[d.ID] <= 0 })
			cur = slices.MinFunc(ds, func(a, b depSpec) int { return cmp.Compare(a.ID, b.ID) }).ID
		}
		cyc := append(slices.Clone(walk[seen[cur]-1:]), cur)
		d := byPack[cyc[0]]
		emitIf(&d, true, "PACK_DEPENDENCY_CYCLE", cyc[0]+":dependencies", "pack_dependency", fmt.Sprintf("Pack dependency cycle detected: %s.", strings.Join(cyc, " -> ")), "Break the circular dependency between Schema Packs.", map[string]any{"cycle": cyc})
		byPack[cyc[0]] = d
	}
	return ids, inDeg, order, byPack
}

func compileOrderedPacks(order []string, active map[string]extCand, diags []Diagnostic) (kernel.BundleDDLPlan, []Diagnostic, error) {
	h, digests, cDiags, retErr := sha256.New(), make(map[string]string, len(order)), []Diagnostic(nil), error(nil)
	for _, id := range order {
		digests[id] = active[id].ext.BundleDigest
		_, _ = fmt.Fprintf(h, "%s=%s\n", id, digests[id])
	}
	bid := fmt.Sprintf("bndl_%x", h.Sum(nil)[:8])
	plan := kernel.BundleDDLPlan{BundleID: bid, CompatibilityClass: "additive_compatible", PackDigests: digests, Kinds: []kernel.KindDDLPlan{}, RelationBindings: []kernel.ConstraintBindingSpec{}}
	for _, id := range order {
		for i, k := range active[id].manifest.SchemaKinds {
			kp, kd, err := compileKindPlan(id, bid, 1, i, k)
			retErr, cDiags, plan.Kinds = cmp.Or(retErr, err), append(cDiags, kd...), append(plan.Kinds, pick(err == nil && len(kd) == 0, []kernel.KindDDLPlan{kp}, nil)...)
		}
		for _, rel := range active[id].manifest.RelationKinds {
			for _, c := range rel.Constraints {
				cb, err := compileConstraintBinding(id, id+"."+rel.Name, rel.Plane, c)
				retErr, plan.RelationBindings = cmp.Or(retErr, err), append(plan.RelationBindings, cb)
			}
		}
	}
	return pick(retErr == nil && len(cDiags) == 0, plan, kernel.BundleDDLPlan{}), append(diags, cDiags...), retErr
}
func containedStat(root, target string) (string, os.FileInfo, error) {
	_, lErr := os.Lstat(target)
	res, eErr := filepath.EvalSymlinks(target)
	fi, sErr := os.Stat(res)
	return res, fi, cmp.Or(lErr, eErr, pick(eErr == nil && !isWithinDir(root, res), errors.New("symlink escapes layer root"), nil), sErr)
}
func loadPackCand(root, ep, name string, isDir bool, pubKeys map[string]ed25519.PublicKey) (string, extCand) {
	if root != "" && isDir && filepath.WalkDir(ep, func(p string, _ fs.DirEntry, e error) error { _, _, s := containedStat(root, p); return cmp.Or(e, s) }) != nil {
		return name, extCand{diags: []Diagnostic{newError("PACK_SYMLINK_FORBIDDEN", "packs/"+name, "pack_security", "Pack contains escaping symlink.", "Keep pack files inside layer root.", nil)}}
	}
	if id, _, dis, err := PeekPackHeader(ep); err == nil && dis && strings.TrimSpace(id) != "" {
		return id, extCand{disabled: true}
	}
	label, raw, err := readPackManifestFromTarget(ep)
	if err != nil {
		return name, extCand{diags: []Diagnostic{newError("PACK_READ_ERROR", "packs/"+name, "schema_manifest", err.Error(), "Provide a readable contained pack manifest.", nil)}}
	}
	var m packManifest
	lowerName := strings.ToLower(name)
	isArchive := !isDir && (strings.HasSuffix(lowerName, ".tar") || strings.HasSuffix(lowerName, ".tar.gz") || strings.HasSuffix(lowerName, ".tgz"))
	lintOpts := LintOptions{PubKeys: pubKeys, RequirePubKeys: len(pubKeys) > 0}
	var diags []Diagnostic
	var migs []namedYAML
	if isDir {
		rep, lErr := LintPath(ep, lintOpts)
		if lErr != nil {
			return name, extCand{diags: []Diagnostic{newError("PACK_READ_ERROR", "packs/"+name, "schema_manifest", lErr.Error(), "Provide a readable contained pack manifest.", nil)}}
		}
		diags = rep.Diagnostics
		migs, _ = readYAMLFiles(filepath.Join(ep, "migrations"))
	} else {
		diags = lintPackBytes(label, raw)
		if isArchive {
			var mErr error
			migs, mErr = readArchiveMigrationYAMLs(ep)
			if mErr != nil {
				return name, extCand{diags: []Diagnostic{newError("PACK_READ_ERROR", "packs/"+name, "schema_manifest", mErr.Error(), "Provide a readable contained pack archive.", nil)}}
			}
			for _, mg := range migs {
				diags = append(diags, lintMigrationBytes("migrations/"+mg.name, mg.raw, lintOpts)...)
			}
		}
	}
	parsed, s0, ops, h := !hasBlockingParseError(diags) && yaml.Unmarshal(raw, &m) == nil, sha256.Sum256(raw), []string(nil), sha256.New()
	_, _ = fmt.Fprintf(h, "pack.yaml\x00%x\n", s0)
	for _, mg := range migs {
		var mb migrationBundle
		_, _ = fmt.Fprintf(h, "migrations/%s\x00%x\n", mg.name, sha256.Sum256(mg.raw))
		_ = yaml.Unmarshal(mg.raw, &mb)
		ops = append(ops, mapSlice(mb.Rules, func(r migrationRule) string { return r.Op })...)
	}
	ops = slices.DeleteFunc(cleanSorted(ops), func(op string) bool { return !validMigrationOps[op] })
	dig := pick(len(migs) > 0, fmt.Sprintf("sha256:%x", h.Sum(nil)), fmt.Sprintf("sha256:%x", s0))
	hasSig, sig := parsed && m.Signature != nil, cmp.Or(m.Signature, &signatureSpec{})
	noSig := regexp.MustCompile(`(?m)^signature:[ \t]*\r?\n(?:[ \t]+.*\r?\n?)*`).ReplaceAll(raw, nil)
	trim := bytes.TrimSpace(noSig)
	sigB, okS := decodeFixedBytes(sig.Sig, ed25519.SignatureSize)
	cands := [][]byte{mustJSON(map[string]any{"api_version": m.APIVersion, "id": m.ID, "version": m.Version, "kernel_api_range": m.KernelAPIRange, "dependencies": m.Dependencies, "schema_kinds": m.SchemaKinds, "relation_kinds": m.RelationKinds, "blueprints": m.Blueprints, "extensions": m.Extensions}), noSig, trim, append(slices.Clone(trim), '\n')}
	sok := hasSig && sig.Sig != "" && len(pubKeys) > 0 && okS && len(pubKeys[sig.KeyID]) == ed25519.PublicKeySize && slices.ContainsFunc(cands, func(b []byte) bool { return sig.Digest == fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }) && slices.ContainsFunc(append(cands, []byte(sig.Digest)), func(msg []byte) bool { return ed25519.Verify(pubKeys[sig.KeyID], msg, sigB) })
	emitIf(&diags, hasSig && sig.Sig != "" && len(pubKeys) > 0 && !sok, "PACK_SIGNATURE_INVALID", label+":signature", "schema_manifest", fmt.Sprintf("Ed25519 pack signature verification failed for key_id %q.", sig.KeyID), "Sign the pack manifest with a trusted Ed25519 key.", map[string]any{"key_id": sig.KeyID})
	return cmp.Or(m.ID, name), extCand{okID: parsed && m.ID != "", manifest: m, diags: diags, ext: LockedExtension{ID: m.ID, Kind: "pack", Version: m.Version, ExecutionTier: "declarative", BundleDigest: dig, SignatureKeyID: pick(hasSig, sig.KeyID, ""), SignatureDigest: pick(hasSig, sig.Digest, ""), SignatureVerified: sok, MigrationOps: ops}}
}
func satisfiesSemVer(verStr, expr string) bool {
	parse := func(s string) (v [3]int, n int, ok bool) {
		ps := strings.Split(strings.Split(strings.Split(strings.TrimSpace(s), "+")[0], "-")[0], ".")
		for i, p := range ps {
			x, err := strconv.Atoi(p)
			v[min(i, 2)], n, ok = x, len(ps), (i == 0 || ok) && len(ps) <= 3 && err == nil && x >= 0
		}
		return
	}
	ver, n, ok := parse(verStr)
	ops := []string{">=", "<=", "^", "~", ">", "<", "="}
	return ok && n == 3 && strings.TrimSpace(expr) != "" && slices.ContainsFunc(strings.Split(expr, "||"), func(cl string) bool {
		toks := strings.Fields(strings.ReplaceAll(cl, ",", " "))
		return len(toks) > 0 && !slices.ContainsFunc(toks, func(tok string) bool {
			i := slices.IndexFunc(ops, func(op string) bool { return strings.HasPrefix(tok, op) })
			op := pick(i >= 0, ops[max(i, 0)], "=")
			t, tn, okP := parse(strings.TrimPrefix(tok, pick(i >= 0, op, "")))
			c, hi := slices.Compare(ver[:], t[:]), pick((op == "~" && tn > 1) || (op == "^" && t[0] == 0 && tn >= 2 && t[1] > 0), [3]int{t[0], t[1] + 1, 0}, pick(op == "^" && t[0] == 0 && t[1] == 0 && tn == 3, [3]int{0, 0, t[2] + 1}, [3]int{t[0] + 1, 0, 0}))
			return tok != "*" && !(okP && (((op == "^" || op == "~") && c >= 0 && slices.Compare(ver[:], hi[:]) < 0) || (op == ">=" && c >= 0) || (op == "<=" && c <= 0) || (op == ">" && c > 0) || (op == "<" && c < 0) || (op == "=" && c == 0)))
		})
	})
}

// PlanWorkspaceLockfile computes extensions.lock.yaml and enforces digest immutability and capability-widening gates.
func PlanWorkspaceLockfile(bundle WorkspaceBundle, lockPath string, opts SyncLockfileOptions) (WorkspaceLockfile, []Diagnostic, error) {
	desired, prev, prevMap, exists, lDiags, diags := WorkspaceLockfile{APIVersion: "marrow.lock/v1", BundleID: bundle.DDLPlan.BundleID, Extensions: normExts(bundle.Extensions)}, WorkspaceLockfile{}, map[string]LockedExtension{}, false, []Diagnostic(nil), []Diagnostic(nil)
	if fi, err := os.Lstat(lockPath); strings.TrimSpace(lockPath) != "" && !errors.Is(err, os.ErrNotExist) {
		raw, rErr := []byte(nil), cmp.Or(err, pick(err == nil && (!fi.Mode().IsRegular() || fi.Size() > maxYAMLBytes), errors.New("lockfile invalid or exceeds 1 MiB"), nil))
		if rErr == nil {
			raw, rErr = os.ReadFile(lockPath)
		}
		if rErr != nil {
			return desired, nil, rErr
		}
		exists, lDiags = true, decodeYAMLStrict(lockPath, bytes.ReplaceAll(bytes.ReplaceAll(raw, []byte("schema_kinds:"), []byte("schemakinds:")), []byte("clipboard_write:"), []byte("clipboardwrite:")), &prev, false)
		emitIf(&lDiags, len(lDiags) == 0 && prev.APIVersion != "marrow.lock/v1", "INVALID_LOCKFILE_VERSION", lockPath+":api_version", "lockfile", fmt.Sprintf("Lockfile api_version %q must be marrow.lock/v1.", prev.APIVersion), "Set api_version to marrow.lock/v1.", nil)
	}
	if len(lDiags) > 0 || emitIf(&lDiags, !exists && opts.CheckOnly, "LOCKFILE_MISSING", lockPath, "lockfile", "Workspace lockfile extensions.lock.yaml does not exist.", "Run 'marrow workspace sync' to create extensions.lock.yaml.", nil) {
		return desired, lDiags, nil
	}
	for _, pe := range normExts(prev.Extensions) {
		prevMap[pe.Kind+":"+pe.ID] = pe
		emitIf(&diags, opts.CheckOnly && exists && !slices.ContainsFunc(desired.Extensions, func(c LockedExtension) bool { return c.Kind == pe.Kind && c.ID == pe.ID }), "LOCKFILE_DRIFT", fmt.Sprintf("%s:%s:%s", lockPath, pe.Kind, pe.ID), "lockfile", fmt.Sprintf("Locked extension %s@%s is no longer active in workspace.", pe.ID, pe.Version), "Run 'marrow workspace sync' to prune stale lockfile entries.", map[string]any{"id": pe.ID, "kind": pe.Kind})
	}
	rank := map[string]int{"declarative": 0, "declarative_worker": 1, "webview_iframe": 2}
	for _, cur := range desired.Extensions {
		p, pe := fmt.Sprintf("%s:%s:%s", lockPath, cur.Kind, cur.ID), prevMap[cur.Kind+":"+cur.ID]
		hasPrev, wide := pe.ID != "", map[string]any{}
		pCaps, cCaps := *cmp.Or(pick(hasPrev, pe.RequestedCapabilities, nil), &PluginCapabilities{}), *cmp.Or(cur.RequestedCapabilities, &PluginCapabilities{})
		maps.Copy(wide, pick(hasPrev && pe.Profile != "profile_1" && cur.Profile == "profile_1", map[string]any{"tier_change": pe.Profile + "->profile_1"}, nil))
		maps.Copy(wide, pick((!hasPrev && cur.ExecutionTier == "webview_iframe") || (hasPrev && rank[cur.ExecutionTier] > rank[pe.ExecutionTier]), map[string]any{"tier_change": pick(hasPrev, pe.ExecutionTier, "none") + "->" + cur.ExecutionTier}, nil))
		pSlices, cSlices := [5][]string{pCaps.Operations, pCaps.SchemaKinds, pCaps.Planes, pe.ConnectAllowlist, pe.MigrationOps}, [5][]string{cCaps.Operations, cCaps.SchemaKinds, cCaps.Planes, cur.ConnectAllowlist, cur.MigrationOps}
		for i, k := range [5]string{"added_operations", "added_schema_kinds", "added_planes", "added_connect_allowlist", "added_migration_ops"} {
			wild := hasPrev && (i == 1 || i == 2) && slices.Contains(pSlices[i], "*")
			out := slices.DeleteFunc(slices.Clone(cSlices[i]), func(x string) bool { return wild || (hasPrev && slices.Contains(pSlices[i], x)) })
			maps.Copy(wide, pick(len(out) > 0, map[string]any{k: out}, nil))
		}
		maps.Copy(wide, pick((!hasPrev || !pCaps.ClipboardWrite) && cCaps.ClipboardWrite, map[string]any{"clipboard_write": true}, nil))
		maps.Copy(wide, pick((!hasPrev || !pCaps.Wasm) && cCaps.Wasm, map[string]any{"wasm": true}, nil))
		maps.Copy(wide, pick(len(wide) > 0, map[string]any{"id": cur.ID, "kind": cur.Kind, "version": cur.Version}, nil))
		digMis := hasPrev && pe.Version == cur.Version && pe.BundleDigest != cur.BundleDigest
		emitIf(&diags, digMis && (opts.CheckOnly || !opts.Relock), "LOCKFILE_DIGEST_MISMATCH", p, "lockfile", fmt.Sprintf("Extension %s@%s digest changed without a version bump.", cur.ID, cur.Version), "Bump version in manifest or pass --relock during local authoring.", map[string]any{"id": cur.ID, "version": cur.Version, "locked_digest": pe.BundleDigest, "actual_digest": cur.BundleDigest})
		emitIf(&diags, !opts.CheckOnly && len(wide) > 0 && !opts.ApproveCapabilities, "CAPABILITY_WIDENING_BLOCKED", p, "capability_gate", fmt.Sprintf("Extension %s@%s widens capabilities or execution risk.", cur.ID, cur.Version), "Review the capability diff and re-run 'marrow workspace sync --approve-capabilities'.", wide)
		_ = !opts.CheckOnly || emitIf(&diags, !hasPrev, "LOCKFILE_DRIFT", p, "lockfile", fmt.Sprintf("Extension %s@%s is not pinned in extensions.lock.yaml.", cur.ID, cur.Version), "Run 'marrow workspace sync' to update extensions.lock.yaml.", map[string]any{"id": cur.ID, "kind": cur.Kind}) || emitIf(&diags, len(wide) > 0, "CAPABILITY_WIDENING_BLOCKED", p, "capability_gate", fmt.Sprintf("Extension %s@%s widens capabilities relative to extensions.lock.yaml.", cur.ID, cur.Version), "Review the capability diff and re-run 'marrow workspace sync --approve-capabilities'.", wide) || emitIf(&diags, !digMis && string(mustJSON(pe)) != string(mustJSON(cur)), "LOCKFILE_DRIFT", p, "lockfile", fmt.Sprintf("Locked metadata for %s@%s differs from workspace state.", cur.ID, cur.Version), "Run 'marrow workspace sync' to update extensions.lock.yaml.", map[string]any{"id": cur.ID, "kind": cur.Kind})
	}
	emitIf(&diags, opts.CheckOnly && exists && len(diags) == 0 && prev.BundleID != desired.BundleID, "LOCKFILE_DRIFT", lockPath+":bundle_id", "lockfile", "Locked bundle_id does not match resolved workspace bundle.", "Run 'marrow workspace sync' to update extensions.lock.yaml.", map[string]any{"locked_bundle_id": prev.BundleID, "actual_bundle_id": desired.BundleID})
	return desired, finishDiags(diags), nil
}

// WriteWorkspaceLockfile writes extensions.lock.yaml atomically via a same-directory temp file and rename.
func WriteWorkspaceLockfile(lockPath string, lf WorkspaceLockfile) error {
	lf.APIVersion, lf.Extensions = cmp.Or(lf.APIVersion, "marrow.lock/v1"), normExts(lf.Extensions)
	raw, mErr := yaml.Marshal(lf)
	raw = bytes.ReplaceAll(bytes.ReplaceAll(raw, []byte("schemakinds:"), []byte("schema_kinds:")), []byte("clipboardwrite:"), []byte("clipboard_write:"))
	if err := cmp.Or(pick(strings.TrimSpace(lockPath) == "" || lf.APIVersion != "marrow.lock/v1", fmt.Errorf("invalid lockfile path or api_version %q", lf.APIVersion), nil), mErr, os.MkdirAll(filepath.Dir(lockPath), 0o755)); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(lockPath), ".extensions.lock.*.tmp")
	if err == nil {
		_, wErr := tmp.Write(raw)
		if err = cmp.Or(wErr, tmp.Chmod(0o644), tmp.Close(), os.Rename(tmp.Name(), lockPath)); err != nil {
			_ = errors.Join(tmp.Close(), os.Remove(tmp.Name()))
		}
	}
	return err
}
func normExts(in []LockedExtension) []LockedExtension {
	out := mapSlice(in, func(e LockedExtension) LockedExtension {
		rc := cmp.Or(e.RequestedCapabilities, &PluginCapabilities{})
		cand := &PluginCapabilities{Operations: cleanSorted(rc.Operations), SchemaKinds: cleanSorted(rc.SchemaKinds), Planes: cleanSorted(rc.Planes), ClipboardWrite: rc.ClipboardWrite, Wasm: rc.Wasm}
		e.RequestedCapabilities, e.ConnectAllowlist, e.MigrationOps = pick(len(cand.Operations)+len(cand.SchemaKinds)+len(cand.Planes) > 0 || cand.ClipboardWrite || cand.Wasm, cand, nil), cleanSorted(e.ConnectAllowlist), cleanSorted(e.MigrationOps)
		return e
	})
	slices.SortFunc(out, func(a, b LockedExtension) int { return cmp.Compare(a.Kind+"\x00"+a.ID, b.Kind+"\x00"+b.ID) })
	return out
}

// DiffBundleAgainstStore compares a compiled BundleDDLPlan against active store kinds and bindings offline.
func DiffBundleAgainstStore(plan kernel.BundleDDLPlan, activeKinds []kernel.KindTableRecord, activeBindings []kernel.ConstraintBindingRecord) (diags []Diagnostic, unapplied []string) {
	byKind, fcOf := make(map[string]kernel.KindTableRecord, len(activeKinds)), func(list []kernel.FieldConstraintSpec, f string) kernel.FieldConstraintSpec {
		i := slices.IndexFunc(list, func(c kernel.FieldConstraintSpec) bool { return c.Field == f })
		return append(list, kernel.FieldConstraintSpec{})[pick(i >= 0, i, len(list))]
	}
	for _, kr := range activeKinds {
		byKind[kr.KindID] = pick(kr.StorageEpoch >= byKind[kr.KindID].StorageEpoch, kr, byKind[kr.KindID])
	}
	plannedKinds := make(map[string]bool, len(plan.Kinds))
	for _, kp := range plan.Kinds {
		plannedKinds[kp.KindID] = true
		kr, exists := byKind[kp.KindID]
		if !exists {
			unapplied = append(unapplied, kp.KindID)
			continue
		}
		nSpec, nObs, addedCols, aDigs, reqBlocked := mapSlice(kp.SpecColumns, func(c kernel.ColumnDef) string { return c.Name }), mapSlice(kp.ObsColumns, func(c kernel.ColumnDef) string { return c.Name }), []string(nil), []string(nil), map[string]bool{}
		for i, pair := range [2][2][]string{{kr.SpecColumns, nSpec}, {kr.ObsColumns, nObs}} {
			for _, c := range pair[0] {
				emitIf(&diags, !slices.Contains(pair[1], c), "SCHEMA_MIGRATION_REQUIRED", kp.KindID+"."+c, "schema_evolution", fmt.Sprintf("Schema Kind %s drops active %s column %q.", kp.KindID, [2]string{"spec", "observed"}[i], c), "Run a signed Schema Upgrade.", nil)
			}
			for _, name := range pair[1] {
				isNew, req := !slices.Contains(pair[0], name), fcOf(kp.FieldConstraints, name).Required
				addedCols = append(addedCols, pick(isNew && !req, []string{name}, nil)...)
				reqBlocked[name] = reqBlocked[name] || emitIf(&diags, isNew && req && !reqBlocked[name], "SCHEMA_MIGRATION_REQUIRED", kp.KindID+"."+name, "schema_evolution", fmt.Sprintf("New required column %s.%s requires backfill migration.", kp.KindID, name), "Run a signed Schema Upgrade.", nil)
			}
		}
		for _, f := range cleanSorted(append(slices.Clone(kr.SpecColumns), kr.ObsColumns...)) {
			a, b := fcOf(kr.FieldConstraints, f), fcOf(kp.FieldConstraints, f)
			pl := pick(a.Plane != "" && b.Plane != "", b.Plane, "")
			a.KindID, b.KindID, a.Field, b.Field, a.Plane, b.Plane = "", "", "", "", pick(pl != "", a.Plane, ""), pl
			emitIf(&diags, (slices.Contains(nSpec, f) || slices.Contains(nObs, f)) && string(mustJSON(a)) != string(mustJSON(b)), "SCHEMA_MIGRATION_REQUIRED", kp.KindID+"."+f, "schema_evolution", fmt.Sprintf("Field constraint changed on %s.%s.", kp.KindID, f), "Run a signed Schema Upgrade.", nil)
		}
		pDigs := mapSlice(kp.Bindings, func(b kernel.ConstraintBindingSpec) string { return b.DefinitionDigest })
		for _, b := range activeBindings {
			aDigs = append(aDigs, pick(b.TargetKind == kp.KindID && (kr.SchemaBundleID == "" || b.SchemaBundleID == "" || b.SchemaBundleID == kr.SchemaBundleID), []string{b.DefinitionDigest}, nil)...)
		}
		emitIf(&diags, !slices.Equal(cleanSorted(pDigs), cleanSorted(aDigs)), "SCHEMA_MIGRATION_REQUIRED", kp.KindID+":constraints", "schema_evolution", fmt.Sprintf("Constraint bindings changed on %s.", kp.KindID), "Run a signed Schema Upgrade.", nil)
		unapplied = append(unapplied, pick(len(addedCols) > 0, []string{fmt.Sprintf("%s(+%s)", kp.KindID, strings.Join(cleanSorted(addedCols), ","))}, nil)...)
	}
	for _, rb := range plan.RelationBindings {
		exact, sameID := false, false
		for _, b := range activeBindings {
			exact, sameID = exact || (b.TargetKind == rb.TargetKind && b.DefinitionDigest == rb.DefinitionDigest), sameID || (b.TargetKind == rb.TargetKind && b.ConstraintID == rb.ConstraintID)
		}
		unapplied = append(unapplied, pick(!exact && !emitIf(&diags, !exact && sameID, "SCHEMA_MIGRATION_REQUIRED", rb.TargetKind+":"+rb.ConstraintID, "schema_evolution", fmt.Sprintf("Relation constraint %s on %s changed.", rb.ConstraintID, rb.TargetKind), "Run a signed Schema Upgrade.", nil), []string{"relation:" + rb.TargetKind + ":" + rb.ConstraintID}, nil)...)
	}
	if len(plan.Kinds) > 0 {
		for kindID := range byKind {
			if !plannedKinds[kindID] {
				unapplied = append(unapplied, "deactivate:"+kindID)
			}
		}
	}
	return finishDiags(diags), cleanSorted(unapplied)
}

func readArchiveMigrationYAMLs(target string) ([]namedYAML, error) {
	f, err := os.Open(target)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var r io.Reader = f
	low := strings.ToLower(target)
	if strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz") {
		gz, gErr := gzip.NewReader(f)
		if gErr != nil {
			return nil, gErr
		}
		defer gz.Close()
		r = gz
	}
	tr := tar.NewReader(r)
	hasRootPack, nestedPrefix := false, ""
	rootMigs, byPrefix := []namedYAML(nil), map[string][]namedYAML{}
	for {
		hdr, nErr := tr.Next()
		if errors.Is(nErr, io.EOF) {
			break
		}
		if nErr != nil {
			return nil, nErr
		}
		rawName := strings.TrimPrefix(hdr.Name, "./")
		if rawName == "" || strings.HasPrefix(rawName, "/") || hdr.Typeflag != tar.TypeReg || hdr.Size > maxYAMLBytes {
			continue
		}
		cleanName := path.Clean(rawName)
		if cleanName == ".." || strings.HasPrefix(cleanName, "../") {
			continue
		}
		if cleanName == "pack.yaml" {
			hasRootPack = true
			continue
		}
		if path.Base(cleanName) == "pack.yaml" && strings.Count(cleanName, "/") == 1 && nestedPrefix == "" {
			nestedPrefix = path.Dir(cleanName)
			continue
		}
		ext := strings.ToLower(path.Ext(cleanName))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		dir := path.Dir(cleanName)
		if dir != "migrations" && !(strings.Count(dir, "/") == 1 && path.Base(dir) == "migrations") {
			continue
		}
		data, rErr := io.ReadAll(io.LimitReader(tr, maxYAMLBytes+1))
		if rErr != nil || len(data) > maxYAMLBytes {
			return nil, cmp.Or(rErr, fmt.Errorf("%s exceeds %d bytes", cleanName, maxYAMLBytes))
		}
		item := namedYAML{name: path.Base(cleanName), raw: data}
		if dir == "migrations" {
			rootMigs = append(rootMigs, item)
		} else {
			pfx := path.Dir(dir)
			byPrefix[pfx] = append(byPrefix[pfx], item)
		}
	}
	out := rootMigs
	if !hasRootPack && nestedPrefix != "" {
		out = byPrefix[nestedPrefix]
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}
func mapSlice[A, B any](in []A, fn func(A) B) []B {
	out := make([]B, len(in))
	for i, v := range in {
		out[i] = fn(v)
	}
	return out
}
func pick[T any](ok bool, t, f T) T    { return map[bool]T{true: t, false: f}[ok] }
func mustJSON(v any) []byte            { b, _ := json.Marshal(v); return b }
func cleanSorted(in []string) []string { return slices.Compact(slices.Sorted(slices.Values(in))) }
func finishDiags(d []Diagnostic) []Diagnostic {
	k := func(x Diagnostic) string { return x.Path + "\n" + x.Code + "\n" + x.Message }
	slices.SortFunc(d, func(a, b Diagnostic) int { return cmp.Compare(k(a), k(b)) })
	return d
}
func emitIf(d *[]Diagnostic, b bool, c, p, k, m, h string, w map[string]any) bool {
	*d = append(*d, pick(b, []Diagnostic{newError(c, p, k, m, h, w)}, nil)...)
	return b
}
