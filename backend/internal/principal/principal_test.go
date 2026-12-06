package principal

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
)

const importPath = "github.com/kyleaupton/arrflix/internal/principal"

func TestWithFrom(t *testing.T) {
	t.Parallel()

	if _, ok := From(context.Background()); ok {
		t.Fatal("bare context reported a principal")
	}

	uid, sid := uuid.New(), uuid.New()
	ctx := With(context.Background(), Anonymous("ua"))
	ctx = With(ctx, Session(uid, sid, "ua"))
	got, ok := From(ctx)
	if !ok {
		t.Fatal("no principal after With")
	}
	if got.Credential != model.CredentialSession || *got.UserID != uid || *got.CredentialID != sid {
		t.Fatalf("inner With did not replace the outer principal: %+v", got)
	}
}

func TestConstructors(t *testing.T) {
	t.Parallel()

	anon := Anonymous("ua")
	if anon.UserID != nil || anon.CredentialID != nil ||
		anon.Credential != model.CredentialNone || anon.Door != model.DoorWeb {
		t.Errorf("anonymous: %+v", anon)
	}
	uid, tid := uuid.New(), uuid.New()
	tok := Token(uid, tid, model.DoorAPI, "agent/1.0")
	if tok.UserID == nil || *tok.UserID != uid || tok.CredentialID == nil || *tok.CredentialID != tid ||
		tok.Credential != model.CredentialToken || tok.Door != model.DoorAPI || tok.Client != "agent/1.0" {
		t.Errorf("token: %+v", tok)
	}
	sys := System("startup")
	if sys.UserID != nil || sys.CredentialID != nil ||
		sys.Credential != model.CredentialSystem || sys.Door != model.DoorSystem || sys.Client != "startup" {
		t.Errorf("system: %+v", sys)
	}
}

// TestSystemCallers fails when principal.System is called outside cmd/api, the
// testapp harness (which boots the app the way cmd/api does) or a test file. A
// system principal anywhere else would let a request-path write be attributed
// to Arrflix instead of the person who made it.
func TestSystemCallers(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	allowed := []string{
		filepath.Join(root, "cmd", "api") + sep,
		filepath.Join(root, "internal", "test", "testapp") + sep,
	}

	var offenders []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == "vendor" || name == "node_modules" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		for _, dir := range allowed {
			if strings.HasPrefix(path, dir) {
				return nil
			}
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		name := importName(f)
		if name == "" {
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "System" {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == name {
				rel, _ := filepath.Rel(root, path)
				offenders = append(offenders, rel+":"+strconv.Itoa(fset.Position(sel.Pos()).Line))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(offenders) > 0 {
		t.Fatalf("principal.System may only be called from cmd/api, internal/test/testapp or tests; called from:\n  %s",
			strings.Join(offenders, "\n  "))
	}
}

// importName is the local name f binds the principal package to, or "" when f
// doesn't import it.
func importName(f *ast.File) string {
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != importPath {
			continue
		}
		if imp.Name != nil {
			return imp.Name.Name
		}
		return "principal"
	}
	return ""
}
