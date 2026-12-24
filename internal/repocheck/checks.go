package repocheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Config holds the directories inspected by RunAll.
type Config struct {
	Root     string
	DocsRoot string
}

// Report is the JSON output envelope emitted by repocheck.
type Report struct {
	Tool        string       `json:"tool"`
	Status      string       `json:"status"`
	ElapsedMs   int64        `json:"elapsed_ms"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

// Diagnostic describes one GOV gate violation.
type Diagnostic struct {
	Severity       string         `json:"severity"`
	Code           string         `json:"code"`
	Path           string         `json:"path"`
	ConstraintKind string         `json:"constraint_kind"`
	Message        string         `json:"message"`
	Witness        map[string]any `json:"witness,omitempty"`
	FixHint        string         `json:"fix_hint"`
	Retryable      bool           `json:"retryable"`
}

type loadedPackage struct {
	relDir     string
	importPath string
	files      []*ast.File
	filePaths  []string
	pkg        *types.Package
}

type ifaceRecord struct {
	pkgRelDir string
	name      string
	filePath  string
	line      int
	iface     *types.Interface
}

type exportEntry struct {
	ImportPath string `json:"ImportPath"`
	Export     string `json:"Export"`
}

type workspaceImporter struct {
	modulePath string
	fset       *token.FileSet
	pkgs       map[string]*loadedPackage
	exports    map[string]string
	gcImp      types.Importer
	srcImp     types.Importer
	inProgress map[string]bool
	cache      map[string]*types.Package
	unresolved map[string]bool
}

func (w *workspaceImporter) Import(path string) (*types.Package, error) {
	if pkg, ok := w.cache[path]; ok {
		return pkg, nil
	}
	if wp, ok := w.pkgs[path]; ok {
		if wp.pkg != nil {
			w.cache[path] = wp.pkg
			return wp.pkg, nil
		}
		if w.inProgress[path] {
			return nil, fmt.Errorf("import cycle involving %s", path)
		}
		return w.checkPackage(wp)
	}
	if _, hasExport := w.exports[path]; hasExport {
		pkg, err := w.gcImp.Import(path)
		if err == nil {
			w.cache[path] = pkg
			return pkg, nil
		}
	}
	pkg, err := w.srcImp.Import(path)
	if err == nil {
		w.cache[path] = pkg
		return pkg, nil
	}
	if w.unresolved != nil && path != w.modulePath && !strings.HasPrefix(path, w.modulePath+"/") {
		w.unresolved[path] = true
	}
	return nil, fmt.Errorf("cannot resolve import %s: %w", path, err)
}

func (w *workspaceImporter) checkPackage(wp *loadedPackage) (*types.Package, error) {
	w.inProgress[wp.importPath] = true
	defer delete(w.inProgress, wp.importPath)

	conf := types.Config{
		Importer:         w,
		IgnoreFuncBodies: true,
		Error:            func(error) {},
	}
	pkg, err := conf.Check(wp.importPath, w.fset, wp.files, nil)
	if pkg == nil && err != nil {
		return nil, err
	}
	wp.pkg = pkg
	w.cache[wp.importPath] = pkg
	return pkg, nil
}

var ratifiedSeams = map[string]map[string]bool{
	"internal/kernel": {"KernelStore": true},
	"internal/schema": {"ValidatorSeam": true, "TransformSeam": true},
	"internal/api":    {"OutboxSinkAdapter": true},
	"internal/mcp":    {"PolicyEvaluatorSeam": true},
}

var allowedImports = map[string]map[string]bool{
	"internal/kernel":    {},
	"internal/cel":       {},
	"internal/repocheck": {},
	"internal/schema":    {"internal/cel": true, "internal/kernel": true},
	"internal/auth":      {"internal/kernel": true},
	"internal/ownership": {"internal/auth": true, "internal/kernel": true},
	"internal/api":       {"internal/auth": true, "internal/ownership": true, "internal/schema": true, "internal/kernel": true},
	"internal/mcp":       {"internal/auth": true, "internal/ownership": true, "internal/schema": true, "internal/kernel": true, "internal/cel": true},
	"internal/cli":       {"internal/schema": true, "internal/kernel": true, "internal/cel": true, "internal/repocheck": true},
	"cmd/marrow":         {"internal/api": true, "internal/mcp": true, "internal/cli": true},
	"tools/repocheck":    {"internal/repocheck": true},
}

var junkDirNames = map[string]bool{
	"utils":   true,
	"util":    true,
	"helpers": true,
	"helper":  true,
	"common":  true,
	"misc":    true,
}

var bannedIdentWords = map[string]bool{
	"man" + "ager":      true,
	"orch" + "estrator": true,
	"sub" + "strate":    true,
	"fab" + "ric":       true,
	"fac" + "ade":       true,
	"bro" + "ker":       true,
	"coord" + "inator":  true,
	"hol" + "istic":     true,
	"poly" + "morphic":  true,
	"seam" + "less":     true,
	"syner" + "gistic":  true,
}

var bannedProseWords = map[string]bool{
	"hol" + "istic":    true,
	"poly" + "morphic": true,
	"seam" + "less":    true,
	"syner" + "gistic": true,
}

var (
	selectStarRe = regexp.MustCompile("(?i)\\b" + "sel" + "ect\\s+\\*")
	rawSQLRe     = regexp.MustCompile("(?i)\\b(" +
		"sel" + "ect\\s+(?:distinct\\s+)?(?:[a-z0-9_.\"`'*(),]+\\s*,\\s*)*[a-z0-9_.\"`'*()]+\\s+" + "fr" + "om\\s+[a-z0-9_.\"`']+" +
		"|" + "ins" + "ert\\s+" + "in" + "to\\s+[a-z0-9_.\"`']+" +
		"|" + "upd" + "ate\\s+[a-z0-9_.\"`']+\\s+" + "s" + "et\\s+[a-z0-9_.\"`']+" +
		"|" + "del" + "ete\\s+" + "fr" + "om\\s+[a-z0-9_.\"`']+" +
		"|" + "cre" + "ate\\s+" + "ta" + "ble\\b" +
		"|" + "alt" + "er\\s+" + "ta" + "ble\\b" +
		"|" + "dr" + "op\\s+" + "ta" + "ble\\b)")
	fenceOpenRe   = regexp.MustCompile("^\\s*(`{3,}|~{3,})")
	headingLineRe = regexp.MustCompile(`^\s*#{1,6}\s+`)
	hrLineRe      = regexp.MustCompile(`^\s*(?:-(?:\s*-){2,}|\*(?:\s*\*){2,}|_(?:\s*_){2,})\s*$`)
	listItemRe    = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])\s+`)
	inlineCodeRe  = regexp.MustCompile("``[^`]+``|`[^`]+`")
	imageLinkRe   = regexp.MustCompile(`!\[([^\]]*)\]\([^)]+\)`)
	mdLinkRe      = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	htmlCommentRe = regexp.MustCompile(`<!--[\s\S]*?-->`)
	ellipsisRe    = regexp.MustCompile(`\.\.\.`)
	abbrevRe      = regexp.MustCompile(`(?i)\b(e\.g|i\.e|vs|etc|cf|no|fig|sec)\.`)
	sentenceEndRe = regexp.MustCompile(`[.!?]["')\]]*(?:\s+|$)`)
)

// RunAll executes all active GOV checks against cfg.Root and cfg.DocsRoot.
func RunAll(cfg Config) (Report, error) {
	report := Report{
		Tool:        "marrow repo check",
		Status:      "pass",
		Diagnostics: []Diagnostic{},
	}

	modulePath, err := readModulePath(filepath.Join(cfg.Root, "go.mod"))
	if err != nil {
		return report, err
	}

	fset := token.NewFileSet()
	pkgs, err := parseWorkspacePackages(cfg.Root, modulePath, fset)
	if err != nil {
		return report, err
	}

	diags := []Diagnostic{}
	diags = append(diags, checkGOV03JunkDirs(cfg.Root)...)
	diags = append(diags, checkGOV05ImportDAG(cfg.Root, modulePath, fset, pkgs)...)
	diags = append(diags, checkGOV07RawSQL(cfg.Root, fset, pkgs)...)
	gov02Diags, err := checkGOV02Interfaces(cfg.Root, modulePath, fset, pkgs)
	if err != nil {
		return report, err
	}
	diags = append(diags, gov02Diags...)
	diags = append(diags, checkGOV10DocCaps(cfg.Root, cfg.DocsRoot)...)
	diags = append(diags, checkGOV11Identifiers(cfg.Root, fset, pkgs)...)
	diags = append(diags, checkGOV11Prose(cfg.Root, cfg.DocsRoot)...)

	sort.Slice(diags, func(i, j int) bool {
		if diags[i].ConstraintKind != diags[j].ConstraintKind {
			return diags[i].ConstraintKind < diags[j].ConstraintKind
		}
		if diags[i].Path != diags[j].Path {
			return diags[i].Path < diags[j].Path
		}
		return diags[i].Code < diags[j].Code
	})

	report.Diagnostics = diags
	if len(diags) > 0 {
		report.Status = "fail"
	}
	return report, nil
}

func readModulePath(goModPath string) (string, error) {
	data, err := os.ReadFile(goModPath)
	if err != nil {
		return "", fmt.Errorf("read go.mod: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "module ") {
			mod := strings.TrimSpace(strings.TrimPrefix(trimmed, "module "))
			if mod != "" {
				return mod, nil
			}
		}
	}
	return "", fmt.Errorf("module directive missing in %s", goModPath)
}

func shouldSkipIgnoredDir(root, path, name string) bool {
	if name == ".git" || name == "vendor" || name == "node_modules" || name == ".venv" {
		return true
	}
	return relSlash(root, path) == "internal/api/static/assets"
}

func shouldSkipWalkDir(root, path, name string) bool {
	return name == "docs" || shouldSkipIgnoredDir(root, path, name)
}

func parseWorkspacePackages(root, modulePath string, fset *token.FileSet) (map[string]*loadedPackage, error) {
	pkgs := make(map[string]*loadedPackage)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && shouldSkipWalkDir(root, path, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		dir := filepath.Dir(path)
		relDir, err := filepath.Rel(root, dir)
		if err != nil {
			return err
		}
		relDir = filepath.ToSlash(relDir)
		impPath := modulePath
		if relDir != "." {
			impPath = modulePath + "/" + relDir
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		wp, ok := pkgs[impPath]
		if !ok {
			wp = &loadedPackage{
				relDir:     relDir,
				importPath: impPath,
			}
			pkgs[impPath] = wp
		}
		wp.files = append(wp.files, f)
		wp.filePaths = append(wp.filePaths, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, wp := range pkgs {
		sort.Slice(wp.filePaths, func(i, j int) bool {
			return wp.filePaths[i] < wp.filePaths[j]
		})
	}
	return pkgs, nil
}

func findGoBinary() (string, bool) {
	if goBin, err := exec.LookPath("go"); err == nil {
		return goBin, true
	}
	if goroot := os.Getenv("GOROOT"); goroot != "" {
		candidate := filepath.Join(goroot, "bin", "go")
		if _, err := os.Stat(candidate); err == nil {
			return candidate, true
		}
	}
	return "", false
}

func loadGoExports(root string, pkgs map[string]*loadedPackage) (map[string]string, bool) {
	exports := make(map[string]string)
	goBin, hasGo := findGoBinary()
	if !hasGo {
		return exports, false
	}
	if len(pkgs) == 0 {
		return exports, true
	}
	targets := make([]string, 0, len(pkgs))
	for _, wp := range pkgs {
		if wp.relDir == "." {
			targets = append(targets, ".")
		} else {
			targets = append(targets, "./"+wp.relDir)
		}
	}
	sort.Strings(targets)
	args := append([]string{"list", "-deps", "-export", "-json"}, targets...)
	cmd := exec.Command(goBin, args...)
	cmd.Dir = root
	cmd.Env = os.Environ()
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		// Even on partial failure, decode any valid entries produced.
		if stdout.Len() == 0 {
			return exports, true
		}
	}
	dec := json.NewDecoder(&stdout)
	for {
		var entry exportEntry
		if err := dec.Decode(&entry); err != nil {
			break
		}
		if entry.ImportPath != "" && entry.Export != "" {
			exports[entry.ImportPath] = entry.Export
		}
	}
	return exports, true
}

func checkGOV02Interfaces(root, modulePath string, fset *token.FileSet, pkgs map[string]*loadedPackage) ([]Diagnostic, error) {
	if len(pkgs) == 0 {
		return nil, nil
	}
	exports, hasGo := loadGoExports(root, pkgs)
	return checkGOV02InterfacesWithExports(root, modulePath, fset, pkgs, exports, hasGo)
}

func checkGOV02InterfacesWithExports(root, modulePath string, fset *token.FileSet, pkgs map[string]*loadedPackage, exports map[string]string, hasGo bool) ([]Diagnostic, error) {
	gcImp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		file, ok := exports[path]
		if !ok || file == "" {
			return nil, fmt.Errorf("no export file for %s", path)
		}
		return os.Open(file)
	})
	imp := &workspaceImporter{
		modulePath: modulePath,
		fset:       fset,
		pkgs:       pkgs,
		exports:    exports,
		gcImp:      gcImp,
		srcImp:     importer.ForCompiler(fset, "source", nil),
		inProgress: make(map[string]bool),
		cache:      make(map[string]*types.Package),
		unresolved: make(map[string]bool),
	}

	keys := make([]string, 0, len(pkgs))
	for k := range pkgs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		wp := pkgs[k]
		if wp.pkg == nil {
			_, _ = imp.checkPackage(wp)
		}
	}

	if !hasGo && len(imp.unresolved) > 0 {
		missing := make([]string, 0, len(imp.unresolved))
		for path := range imp.unresolved {
			missing = append(missing, path)
		}
		sort.Strings(missing)
		return nil, fmt.Errorf("GOV-02 requires the go toolchain to resolve external imports: %s", strings.Join(missing, ", "))
	}

	var concretes []*types.Named
	var interfaces []ifaceRecord

	for _, k := range keys {
		wp := pkgs[k]
		if wp.pkg == nil {
			continue
		}
		scope := wp.pkg.Scope()
		for _, name := range scope.Names() {
			obj := scope.Lookup(name)
			typeName, ok := obj.(*types.TypeName)
			if !ok || typeName.IsAlias() {
				continue
			}
			named, ok := typeName.Type().(*types.Named)
			if !ok {
				continue
			}
			iface, isIface := named.Underlying().(*types.Interface)
			if !isIface {
				concretes = append(concretes, named)
				continue
			}
			if iface.NumMethods() == 0 || !iface.IsMethodSet() {
				continue
			}
			pos := fset.Position(typeName.Pos())
			relFile := relSlash(root, pos.Filename)
			interfaces = append(interfaces, ifaceRecord{
				pkgRelDir: wp.relDir,
				name:      name,
				filePath:  relFile,
				line:      pos.Line,
				iface:     iface,
			})
		}
	}

	var diags []Diagnostic
	for _, rec := range interfaces {
		if allow, ok := ratifiedSeams[rec.pkgRelDir]; ok && allow[rec.name] {
			continue
		}
		implCount := 0
		var implNames []string
		for _, c := range concretes {
			if types.Implements(c, rec.iface) || types.Implements(types.NewPointer(c), rec.iface) {
				implCount++
				implNames = append(implNames, c.Obj().Pkg().Path()+"."+c.Obj().Name())
			}
		}
		if implCount < 2 {
			diags = append(diags, Diagnostic{
				Severity:       "error",
				Code:           "GOV_02_SINGLE_IMPL_INTERFACE",
				Path:           fmt.Sprintf("%s:%d", rec.filePath, rec.line),
				ConstraintKind: "GOV-02",
				Message:        fmt.Sprintf("Interface %s has %d concrete implementation(s); minimum is 2.", rec.name, implCount),
				Witness: map[string]any{
					"package":         rec.pkgRelDir,
					"interface":       rec.name,
					"implementations": implCount,
					"matched_types":   implNames,
				},
				FixHint:   "Use a concrete type directly, or ratify the seam in docs/architecture/ARCHITECTURE.md.",
				Retryable: true,
			})
		}
	}
	return diags, nil
}

func checkGOV03JunkDirs(root string) []Diagnostic {
	var diags []Diagnostic
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || path == root {
			return nil
		}
		name := d.Name()
		if shouldSkipWalkDir(root, path, name) {
			return filepath.SkipDir
		}
		if junkDirNames[strings.ToLower(name)] {
			rel := relSlash(root, path)
			diags = append(diags, Diagnostic{
				Severity:       "error",
				Code:           "GOV_03_JUNK_DIRECTORY",
				Path:           rel,
				ConstraintKind: "GOV-03",
				Message:        fmt.Sprintf("Directory %q is a banned junk-drawer folder.", name),
				Witness:        map[string]any{"directory": rel},
				FixHint:        "Move each function into the domain package that owns its invariant.",
				Retryable:      true,
			})
		}
		return nil
	})
	return diags
}

func layerOf(relDir string) (string, bool) {
	parts := strings.Split(filepath.ToSlash(relDir), "/")
	if len(parts) < 2 {
		return "", false
	}
	if parts[0] == "internal" || parts[0] == "cmd" || parts[0] == "tools" {
		return parts[0] + "/" + parts[1], true
	}
	return "", false
}

func checkGOV05ImportDAG(root, modulePath string, fset *token.FileSet, pkgs map[string]*loadedPackage) []Diagnostic {
	var diags []Diagnostic
	for _, wp := range pkgs {
		srcLayer, ok := layerOf(wp.relDir)
		if !ok {
			continue
		}
		allowed, known := allowedImports[srcLayer]
		if !known {
			diags = append(diags, Diagnostic{
				Severity:       "error",
				Code:           "GOV_05_UNKNOWN_LAYER",
				Path:           wp.relDir,
				ConstraintKind: "GOV-05",
				Message:        fmt.Sprintf("Package layer %s is not listed in ARCHITECTURE.md.", srcLayer),
				Witness:        map[string]any{"layer": srcLayer},
				FixHint:        "Place code in a ratified layer or update ARCHITECTURE.md §2 first.",
				Retryable:      true,
			})
			continue
		}
		for _, f := range wp.files {
			for _, spec := range f.Imports {
				impPath, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					continue
				}
				if !strings.HasPrefix(impPath, modulePath+"/") {
					continue
				}
				targetRel := strings.TrimPrefix(impPath, modulePath+"/")
				dstLayer, ok := layerOf(targetRel)
				if !ok || dstLayer == srcLayer {
					continue
				}
				if !allowed[dstLayer] {
					pos := fset.Position(spec.Pos())
					diags = append(diags, Diagnostic{
						Severity:       "error",
						Code:           "GOV_05_IMPORT_DAG_VIOLATION",
						Path:           fmt.Sprintf("%s:%d", relSlash(root, pos.Filename), pos.Line),
						ConstraintKind: "GOV-05",
						Message:        fmt.Sprintf("Layer %s must not import %s.", srcLayer, dstLayer),
						Witness: map[string]any{
							"source_layer": srcLayer,
							"target_layer": dstLayer,
							"import_path":  impPath,
						},
						FixHint:   "Remove the upward or forbidden import to preserve the one-way DAG.",
						Retryable: true,
					})
				}
			}
		}
	}
	return diags
}

func checkGOV07RawSQL(root string, fset *token.FileSet, pkgs map[string]*loadedPackage) []Diagnostic {
	var diags []Diagnostic
	for _, wp := range pkgs {
		layer, _ := layerOf(wp.relDir)
		inKernel := layer == "internal/kernel"
		for _, f := range wp.files {
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				val, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				pos := fset.Position(lit.Pos())
				loc := fmt.Sprintf("%s:%d", relSlash(root, pos.Filename), pos.Line)
				if selectStarRe.MatchString(val) {
					diags = append(diags, Diagnostic{
						Severity:       "error",
						Code:           "GOV_07_SELECT_STAR",
						Path:           loc,
						ConstraintKind: "GOV-07",
						Message:        "Wildcard column query is banned in all packages.",
						Witness:        map[string]any{"layer": layer},
						FixHint:        "List explicit column names in the query.",
						Retryable:      true,
					})
					return true
				}
				if !inKernel && rawSQLRe.MatchString(val) {
					diags = append(diags, Diagnostic{
						Severity:       "error",
						Code:           "GOV_07_RAW_SQL_OUTSIDE_KERNEL",
						Path:           loc,
						ConstraintKind: "GOV-07",
						Message:        "Raw SQL literal found outside internal/kernel.",
						Witness:        map[string]any{"layer": layer},
						FixHint:        "Move query construction into internal/kernel.",
						Retryable:      true,
					})
				}
				return true
			})
		}
	}
	return diags
}

func checkGOV10DocCaps(root, docsRoot string) []Diagnostic {
	var diags []Diagnostic
	seen := make(map[string]bool)

	checkCap := func(path string, maxLines int, ruleDesc string) {
		clean := filepath.Clean(path)
		if seen[clean] {
			return
		}
		data, err := os.ReadFile(clean)
		if err != nil {
			return
		}
		seen[clean] = true
		lines := countLines(string(data))
		if lines > maxLines {
			diags = append(diags, Diagnostic{
				Severity:       "error",
				Code:           "GOV_10_DOC_LINE_CAP",
				Path:           relSlash(root, clean),
				ConstraintKind: "GOV-10",
				Message:        fmt.Sprintf("File has %d lines; limit is %s.", lines, ruleDesc),
				Witness:        map[string]any{"lines": lines, "max_lines": maxLines},
				FixHint:        "Trim prose to fit the hard line cap.",
				Retryable:      true,
			})
		}
	}

	rootClean := filepath.Clean(root)
	walkBases := []string{rootClean}
	if !isWithinDir(docsRoot, rootClean) {
		walkBases = append(walkBases, filepath.Clean(docsRoot))
	}
	for _, base := range walkBases {
		_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if path != base && shouldSkipIgnoredDir(root, path, d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			switch d.Name() {
			case "AGENTS.md":
				checkCap(path, 149, "< 150 lines")
			case "DESIGN.md":
				if isWithinDir(path, docsRoot) || filepath.Clean(filepath.Dir(path)) == rootClean {
					checkCap(path, 180, "<= 180 lines")
				}
			case "ARCHITECTURE.md":
				if isWithinDir(path, docsRoot) || filepath.Clean(filepath.Dir(path)) == rootClean {
					checkCap(path, 250, "<= 250 lines")
				}
			}
			return nil
		})
	}
	return diags
}

func isWithinDir(path, dir string) bool {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absDir, absPath)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

func checkGOV11Identifiers(root string, fset *token.FileSet, pkgs map[string]*loadedPackage) []Diagnostic {
	var diags []Diagnostic
	checkName := func(name string, pos token.Pos, kind string) {
		for _, tok := range splitIdentTokens(name) {
			lower := strings.ToLower(tok)
			if bannedIdentWords[lower] {
				p := fset.Position(pos)
				diags = append(diags, Diagnostic{
					Severity:       "error",
					Code:           "GOV_11_BANNED_IDENTIFIER",
					Path:           fmt.Sprintf("%s:%d", relSlash(root, p.Filename), p.Line),
					ConstraintKind: "GOV-11",
					Message:        fmt.Sprintf("%s %q contains banned term %q.", kind, name, lower),
					Witness:        map[string]any{"identifier": name, "token": lower, "kind": kind},
					FixHint:        "Rename to the concrete data or action performed.",
					Retryable:      true,
				})
				return
			}
		}
	}

	for _, wp := range pkgs {
		for _, f := range wp.files {
			checkName(f.Name.Name, f.Name.Pos(), "Package")
			ast.Inspect(f, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.TypeSpec:
					checkName(node.Name.Name, node.Name.Pos(), "Type")
				case *ast.FuncDecl:
					checkName(node.Name.Name, node.Name.Pos(), "Function")
				}
				return true
			})
		}
	}
	return diags
}

func splitIdentTokens(ident string) []string {
	var tokens []string
	for _, part := range strings.Split(ident, "_") {
		if part == "" {
			continue
		}
		runes := []rune(part)
		start := 0
		for i := 1; i < len(runes); i++ {
			prev := runes[i-1]
			cur := runes[i]
			var next rune
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			boundary := (unicode.IsLower(prev) || unicode.IsDigit(prev)) && unicode.IsUpper(cur)
			acronymEnd := unicode.IsUpper(prev) && unicode.IsUpper(cur) && unicode.IsLower(next)
			if boundary || acronymEnd {
				tokens = append(tokens, string(runes[start:i]))
				start = i
			}
		}
		tokens = append(tokens, string(runes[start:]))
	}
	return tokens
}

func checkGOV11Prose(root, docsRoot string) []Diagnostic {
	var files []string
	seen := make(map[string]bool)
	addFile := func(p string) {
		clean := filepath.Clean(p)
		if !seen[clean] {
			seen[clean] = true
			files = append(files, clean)
		}
	}

	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && shouldSkipIgnoredDir(root, path, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "AGENTS.md" {
			addFile(path)
		}
		return nil
	})

	_ = filepath.WalkDir(docsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "rfcs" || (path != docsRoot && shouldSkipIgnoredDir(root, path, d.Name())) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".md") || d.Name() == "research.md" {
			return nil
		}
		addFile(path)
		return nil
	})

	sort.Strings(files)
	var diags []Diagnostic
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		rel := relSlash(root, f)
		diags = append(diags, checkMarkdownFile(rel, string(data))...)
	}
	return diags
}

type proseUnit struct {
	startLine int
	text      string
}

func checkMarkdownFile(relPath, content string) []Diagnostic {
	units := extractProseUnits(content)
	var diags []Diagnostic
	for _, unit := range units {
		cleaned := cleanProseText(unit.text)
		for _, sent := range splitSentences(cleaned) {
			words := countProseWords(sent)
			if words > 25 {
				excerpt := sent
				if len(excerpt) > 90 {
					excerpt = excerpt[:90] + "..."
				}
				diags = append(diags, Diagnostic{
					Severity:       "error",
					Code:           "GOV_11_SENTENCE_TOO_LONG",
					Path:           fmt.Sprintf("%s:%d", relPath, unit.startLine),
					ConstraintKind: "GOV-11",
					Message:        fmt.Sprintf("Prose sentence has %d words; limit is 25.", words),
					Witness: map[string]any{
						"words":   words,
						"excerpt": excerpt,
					},
					FixHint:   "Split into active-voice sentences of at most 25 words.",
					Retryable: true,
				})
			}
			for _, w := range strings.Fields(sent) {
				bare := strings.ToLower(strings.Trim(w, ".,;:!?\"'()[]{}*"))
				if bannedProseWords[bare] {
					diags = append(diags, Diagnostic{
						Severity:       "error",
						Code:           "GOV_11_BANNED_PROSE_TERM",
						Path:           fmt.Sprintf("%s:%d", relPath, unit.startLine),
						ConstraintKind: "GOV-11",
						Message:        fmt.Sprintf("Prose contains banned term %q.", bare),
						Witness:        map[string]any{"term": bare},
						FixHint:        "Replace with concrete technical wording.",
						Retryable:      true,
					})
				}
			}
		}
	}
	return diags
}

func extractProseUnits(content string) []proseUnit {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(content, "\n")

	i := 0
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for j := 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "---" {
				i = j + 1
				break
			}
		}
	}

	var units []proseUnit
	var curLines []string
	curStart := 0
	flush := func() {
		if len(curLines) > 0 {
			units = append(units, proseUnit{
				startLine: curStart,
				text:      strings.Join(curLines, " "),
			})
			curLines = nil
		}
	}

	inFence := false
	var fenceChar byte
	fenceLen := 0
	inComment := false

	for ; i < len(lines); i++ {
		lineNum := i + 1
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)

		if inFence {
			if isClosingFence(trimmed, fenceChar, fenceLen) {
				inFence = false
			}
			continue
		}
		if m := fenceOpenRe.FindStringSubmatch(raw); m != nil {
			flush()
			inFence = true
			fenceChar = m[1][0]
			fenceLen = len(m[1])
			continue
		}
		if inComment {
			if strings.Contains(raw, "-->") {
				inComment = false
			}
			continue
		}
		if strings.HasPrefix(trimmed, "<!--") {
			flush()
			if !strings.Contains(trimmed, "-->") {
				inComment = true
			}
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "|") || headingLineRe.MatchString(raw) || hrLineRe.MatchString(raw) {
			flush()
			continue
		}

		// Strip blockquote prefixes before checking list items.
		body := raw
		for {
			tb := strings.TrimLeft(body, " \t")
			if strings.HasPrefix(tb, ">") {
				body = strings.TrimPrefix(tb, ">")
				body = strings.TrimPrefix(body, " ")
				continue
			}
			break
		}
		if strings.TrimSpace(body) == "" {
			flush()
			continue
		}
		if loc := listItemRe.FindStringIndex(body); loc != nil {
			flush()
			curStart = lineNum
			curLines = append(curLines, strings.TrimSpace(body[loc[1]:]))
			continue
		}
		if len(curLines) == 0 {
			curStart = lineNum
		}
		curLines = append(curLines, strings.TrimSpace(body))
	}
	flush()
	return units
}

func isClosingFence(trimmed string, ch byte, minLen int) bool {
	if len(trimmed) < minLen {
		return false
	}
	count := 0
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			if strings.TrimSpace(trimmed[i:]) == "" {
				break
			}
			return false
		}
		count++
	}
	return count >= minLen
}

func cleanProseText(s string) string {
	s = htmlCommentRe.ReplaceAllString(s, " ")
	s = inlineCodeRe.ReplaceAllString(s, "CODE")
	s = imageLinkRe.ReplaceAllString(s, "$1")
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = ellipsisRe.ReplaceAllString(s, " ")
	s = abbrevRe.ReplaceAllStringFunc(s, func(m string) string {
		return strings.ReplaceAll(strings.TrimSuffix(m, "."), ".", "")
	})
	return s
}

func splitSentences(s string) []string {
	var out []string
	locs := sentenceEndRe.FindAllStringIndex(s, -1)
	start := 0
	for _, loc := range locs {
		end := loc[1]
		seg := strings.TrimSpace(s[start:end])
		if seg != "" {
			out = append(out, seg)
		}
		start = end
	}
	if start < len(s) {
		if tail := strings.TrimSpace(s[start:]); tail != "" {
			out = append(out, tail)
		}
	}
	return out
}

func countProseWords(s string) int {
	count := 0
	for _, tok := range strings.Fields(s) {
		hasAlphaNum := false
		for _, r := range tok {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				hasAlphaNum = true
				break
			}
		}
		if hasAlphaNum {
			count++
		}
	}
	return count
}

func relSlash(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}
