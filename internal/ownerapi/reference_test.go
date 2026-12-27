package ownerapi

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// apiSources is this package's files that are no test, by name.
func apiSources(t *testing.T) map[string]string {
	t.Helper()
	names, err := filepath.Glob("*.go")
	require.NoError(t, err)
	out := map[string]string{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		require.NoError(t, err)
		out[name] = string(raw)
	}
	require.NotEmpty(t, out)
	return out
}

// TestPackage_HoldsNoStoreWrite: the package reads and writes nothing of
// its own. It imports no store, no database, no file layer and no event
// log: every read and every write is behind the Backend, in the packages
// whose tests hold their rules. The list is the whole of what it may import.
func TestPackage_HoldsNoStoreWrite(t *testing.T) {
	const module = "github.com/arctop/seamless/"
	allowed := []string{
		"internal/access",   // who a request speaks for: the door's checks
		"internal/approval", // the phone contract's types and errors
		"internal/devices",  // the phone the edge marked, the prefix
		"internal/diary",    // the Diary's day model, mapped to the wire
		"internal/needs",    // the item model and its sums
		"internal/notify",   // the wake signals
		"internal/phonemsg", // the signed messages' value types
		"internal/validate", // name guards
		"jcs",               // strict JSON
	}
	fset := token.NewFileSet()
	for name := range apiSources(t) {
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		require.NoError(t, err)
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			require.NoError(t, err)
			require.NotEqual(t, "database/sql", path, "%s reads a database", name)
			require.NotEqual(t, "os", path, "%s touches the file system", name)
			if rest, ok := strings.CutPrefix(path, module); ok {
				require.Contains(t, allowed, rest, "%s imports %s", name, path)
			}
		}
	}
}

// TestPackage_ServesTheReadersDecisions: what a phone may decide is never
// computed here. An item's decisions are the ones the reader built into its
// sealed bytes, and the phone's column of the table is in no answer: with no
// sub named, needs.DecisionsFor and needs.PhoneRows say that a phone signs a
// device's pairing whatever the device is.
func TestPackage_ServesTheReadersDecisions(t *testing.T) {
	files := apiSources(t)
	for _, name := range []string{"phone_read.go", "phone_read_item.go"} {
		raw, err := os.ReadFile(filepath.Join("..", "console", name))
		require.NoError(t, err)
		files["console/"+name] = string(raw)
	}
	for name, src := range files {
		for _, call := range []string{"PhoneRows(", "DecisionsFor(", "PhoneSigns", "PhonePage"} {
			require.False(t, strings.Contains(src, call), "%s reads the phone's column: %s", name, call)
		}
	}
	for _, typ := range apiWireTypes() {
		for _, m := range membersOf(typ) {
			require.NotEqual(t, "phone", m.Name, "%s carries a phone column", typ.Name())
		}
	}
}

// apiWireTypes is every struct type an answer or an event can hold.
func apiWireTypes() []reflect.Type {
	roots := []reflect.Type{reflect.TypeFor[Problem](), reflect.TypeFor[StreamOpen](), reflect.TypeFor[StreamReset](), reflect.TypeFor[StreamEnd](),
		reflect.TypeFor[Signal]()}
	for _, e := range Reference() {
		if e.Answer != nil {
			roots = append(roots, reflect.TypeOf(e.Answer))
		}
	}
	return wireTypes(roots...)
}

// TestWire_EveryMemberIsDocumentedAndItsOwn: each member of each wire type
// has a JSON name in the wire's one style and a line for the reference page,
// and each type is this package's own: an answer cannot hold a type of
// another package, whose encoding (a push subscription's, say, which prints
// its secrets) this package's tests would not see.
func TestWire_EveryMemberIsDocumentedAndItsOwn(t *testing.T) {
	name := regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	own := reflect.TypeFor[Problem]().PkgPath()
	types := apiWireTypes()
	require.Greater(t, len(types), 40)
	var check func(t *testing.T, owner string, typ reflect.Type)
	check = func(t *testing.T, owner string, typ reflect.Type) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice:
			check(t, owner, typ.Elem())
		case reflect.Map:
			require.Equal(t, reflect.String, typ.Key().Kind(), owner)
			check(t, owner, typ.Elem())
		case reflect.Struct:
			require.Equal(t, own, typ.PkgPath(), "%s holds a type of another package: %s", owner, typ)
		case reflect.String, reflect.Bool, reflect.Int:
			if typ.PkgPath() != "" {
				require.Equal(t, own, typ.PkgPath(), "%s: %s", owner, typ)
			}
		default:
			require.Failf(t, "a kind the wire does not use", "%s: %s", owner, typ)
		}
	}
	for _, typ := range types {
		seen := map[string]bool{}
		for i := range typ.NumField() {
			f := typ.Field(i)
			where := typ.Name() + "." + f.Name
			require.True(t, f.IsExported(), where)
			require.False(t, f.Anonymous, "%s: an embedded type hides what the answer holds", where)
			tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			require.Regexp(t, name, tag, where)
			require.False(t, seen[tag], "%s: the member %q twice", where, tag)
			seen[tag] = true
			require.True(t, strings.HasSuffix(f.Tag.Get("doc"), "."), "%s has no line for the reference page", where)
			check(t, where, f.Type)
		}
	}
	// The push address is another package's handler, held as an http.Handler:
	// no type of that package is named here (the import list says so too).
	for file, src := range apiSources(t) {
		require.False(t, strings.Contains(src, "Subscription") || strings.Contains(src, "push.Registration"), file)
	}
}

// TestReference_IsTheRouteTable: the page lists exactly what is served, the
// five addresses of the edge included, and shows an answer for each.
func TestReference_IsTheRouteTable(t *testing.T) {
	h, err := New(Config{Backend: newAPIFake(t)})
	require.NoError(t, err)
	seen := map[string]bool{}
	names := map[string]bool{}
	var elsewhere []string
	page := Markdown()
	for _, rt := range h.routes {
		key := rt.Method + " " + rt.Path
		require.False(t, seen[key], "%s twice", key)
		seen[key] = true
		require.False(t, names[rt.Name()], "the name %s twice", rt.Name())
		names[rt.Name()] = true
		require.NotEmpty(t, rt.Says, key)
		require.Equal(t, rt.Elsewhere, rt.serve == nil, "%s: served here, or by the edge", key)
		require.Equal(t, rt.Open && !rt.Elsewhere, rt.open, "%s: only hello is open here", key)
		require.Contains(t, page, "## "+rt.Method+" "+rt.Address()+" {#"+rt.Name()+"}")
		if rt.Elsewhere {
			elsewhere = append(elsewhere, rt.Address())
			require.NotEmpty(t, rt.Members, key)
			continue
		}
		if rt.Push {
			// Another package's handler answers: its members are stated by
			// hand, and its answers are its own tests' to hold.
			require.True(t, rt.push, key)
			require.Equal(t, rt.Method == "DELETE", len(rt.Members) == 0, key)
			continue
		}
		_, has := Golden(rt.Name())
		require.True(t, has, "%s has no golden answer", key)
		if rt.Path != "stream" {
			require.NotNil(t, rt.Answer, key)
		}
	}
	slices.Sort(elsewhere)
	want := slices.Clone(edgePaths)
	slices.Sort(want)
	require.Equal(t, want, elsewhere, "the edge's addresses are documented, each once, and served by the edge alone")
	require.Equal(t, 23, len(h.routes))

	// The page is a function of the code: twice the same, in the docs' words.
	require.Equal(t, page, Markdown())
	for _, never := range []string{"\u2014", "\u2013", "TODO", "the user", "the founder"} {
		require.NotContains(t, page, never)
	}
	for _, typ := range apiWireTypes() {
		if typ.Name() == "" {
			continue
		}
		require.Contains(t, page, "### "+typ.Name()+" {#type-"+strings.ToLower(typ.Name())+"}", typ.Name())
	}
	// A link to a type is a link to a section.
	for _, m := range regexp.MustCompile(`\(#(type-[a-z]+)\)`).FindAllStringSubmatch(page, -1) {
		require.Contains(t, page, "{#"+m[1]+"}")
	}
}
