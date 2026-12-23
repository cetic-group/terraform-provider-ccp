// Package textguard holds repository-wide checks on the text the provider
// shows to its users (cetic-cloud-platform#2540).
//
// Everything a practitioner reads, during `terraform validate`, `plan`,
// `apply` or `import` and on the registry, is in English and carries no em
// dash: schema descriptions, diagnostics, validator messages, logs, the
// documentation, the examples and the README.
//
// The Go side is checked on the string literals of the non-test sources,
// found with go/ast: comments are not user facing and are left alone.
package textguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const emDash = "\u2014"

// frenchWords are frequent French words that are not English words.
//
// "par" is left out on purpose: it is also the region code `PAR`.
const frenchWords = "le|la|les|une|des|du|pour|avec|est|veuillez|pas|dans|sur|aucun|aucune|doit|ou|et|au|aux|cette|sont|peut|lors|depuis|qui|que|il|elle|erreur|requis|introuvable|valeur|attendu|champ|fichier|ressource|protocole|adresse|impossible|ce|se|ne|mais|selon|vers|si"

// frenchHint is a heuristic: French accented letters, elided articles
// (d'un, l'API, qu'à...), the French space before a colon, and frequent
// French words that are not English words.
var frenchHint = regexp.MustCompile(`(?i)` +
	`[àâçéèêëîïôûùüÿœ]` +
	`|\b(d|l|qu|n|c|j|s)'[a-zàâéèêîôû]` +
	`|[a-z)\x60] : ` +
	`|\b(` + frenchWords + `)\b`)

// frenchHintDocs is the same heuristic without the colon rule, which HCL
// `for` expressions (`for x in y : x.name`) would trip in the documentation.
var frenchHintDocs = regexp.MustCompile(`(?i)` +
	`[àâçéèêëîïôûùüÿœ]` +
	`|\b(d|l|qu|n|c|j|s)'[a-zàâéèêîôû]` +
	`|\b(` + frenchWords + `)\b`)

// allowedFrench lists the only legitimate matches: proper names.
var allowedFrench = []string{"Côte d'Ivoire"}

func stripAllowed(s string) string {
	for _, a := range allowedFrench {
		s = strings.ReplaceAll(s, a, "")
	}
	return s
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repository root not found from %s: %v", root, err)
	}
	return root
}

type literal struct {
	pos   string
	value string
}

// goLiterals returns the string literals of every non-test Go file under
// root, struct tags and import paths excluded.
func goLiterals(t *testing.T, root string) []literal {
	t.Helper()
	var out []literal
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "testdata", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		skip := map[*ast.BasicLit]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.Field:
				if v.Tag != nil {
					skip[v.Tag] = true
				}
			case *ast.ImportSpec:
				skip[v.Path] = true
			case *ast.BasicLit:
				if v.Kind != token.STRING || skip[v] {
					return true
				}
				s, err := strconv.Unquote(v.Value)
				if err != nil {
					s = v.Value
				}
				pos := fset.Position(v.Pos())
				rel, _ := filepath.Rel(root, pos.Filename)
				out = append(out, literal{pos: rel + ":" + strconv.Itoa(pos.Line), value: s})
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 1000 {
		t.Fatalf("only %d string literals found under %s: the walk is broken", len(out), root)
	}
	return out
}

// docFiles returns the published text files: docs/, examples/, templates/
// (when present), README.md and CHANGELOG.md.
func docFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, dir := range []string{"docs", "examples", "templates"} {
		base := filepath.Join(root, dir)
		if _, err := os.Stat(base); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				out = append(out, p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	out = append(out, filepath.Join(root, "README.md"), filepath.Join(root, "CHANGELOG.md"))
	if len(out) < 50 {
		t.Fatalf("only %d documentation files found: the walk is broken", len(out))
	}
	return out
}

func TestNoEmDashInGoStrings(t *testing.T) {
	for _, l := range goLiterals(t, repoRoot(t)) {
		if strings.Contains(l.value, emDash) {
			t.Errorf("%s: em dash in a string literal: %q", l.pos, l.value)
		}
	}
}

func TestNoEmDashInDocs(t *testing.T) {
	root := repoRoot(t)
	for _, p := range docFiles(t, root) {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, p)
		for i, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, emDash) {
				t.Errorf("%s:%d: em dash: %s", rel, i+1, line)
			}
		}
	}
}

func TestNoFrenchInGoStrings(t *testing.T) {
	for _, l := range goLiterals(t, repoRoot(t)) {
		if m := frenchHint.FindString(stripAllowed(l.value)); m != "" {
			t.Errorf("%s: looks like French (%q): %q", l.pos, m, l.value)
		}
	}
}

// The CHANGELOG is left out: it quotes API messages verbatim, and those are
// in French.
func TestNoFrenchInDocs(t *testing.T) {
	root := repoRoot(t)
	for _, p := range docFiles(t, root) {
		if filepath.Base(p) == "CHANGELOG.md" {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, p)
		for i, line := range strings.Split(string(b), "\n") {
			if m := frenchHintDocs.FindString(stripAllowed(line)); m != "" {
				t.Errorf("%s:%d: looks like French (%q): %s", rel, i+1, m, line)
			}
		}
	}
}

// TestHeuristicCatchesFrench pins what the heuristic must flag, and what it
// must leave alone, so that loosening it is noticed.
func TestHeuristicCatchesFrench(t *testing.T) {
	for _, s := range []string{
		"Immutable: toute modification force la recréation.",
		"Snapshot d'un container.",
		"Protocole : `tcp`",
		"1 (dev) ou 3 (prod, HA).",
		"membre introuvable",
		"ce cluster ne se supprime pas",
		"mais selon la région",
		"bascule vers si besoin",
	} {
		if !frenchHint.MatchString(s) {
			t.Errorf("not flagged as French: %q", s)
		}
	}
	for _, s := range []string{
		"Immutable: any change forces replacement.",
		"A quota is changed, never un-set.",
		"must be a non-empty string",
		"Region identifier (e.g. RNN, PAR, ABJ).",
		"`PAR` (Paris, France), or `ABJ` (Abidjan, " + "Côte d'Ivoire" + ").",
	} {
		if m := frenchHint.FindString(stripAllowed(s)); m != "" {
			t.Errorf("English flagged as French (%q): %q", m, s)
		}
	}
}
