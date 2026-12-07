package main

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/live"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/trends"
)

// Elke operatie hoort bij precies één eigenaar (tag = Go-pakket, zie cloud/README.md).
var ownerTags = map[string]bool{
	"platform": true, "auth": true, "org": true, "templates": true, "clients": true,
	"devices": true, "sync": true, "live": true, "trends": true, "ai": true,
}

var methods = []string{"get", "put", "post", "delete", "patch", "head", "options"}

func loadSpec(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile("../../openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec map[string]any
	if err := yaml.Unmarshal(data, &spec); err != nil {
		t.Fatalf("openapi.yaml is geen geldige YAML: %v", err)
	}
	return spec
}

func TestOpenAPIContract(t *testing.T) {
	spec := loadSpec(t)
	if spec["openapi"] != "3.1.0" {
		t.Fatalf("openapi-versie: %v", spec["openapi"])
	}
	paths, _ := spec["paths"].(map[string]any)
	if len(paths) < 50 {
		t.Fatalf("slechts %d paden", len(paths))
	}
	declared := map[string]bool{}
	for _, tg := range spec["tags"].([]any) {
		declared[tg.(map[string]any)["name"].(string)] = true
	}
	for tag := range ownerTags {
		if !declared[tag] {
			t.Errorf("tag %s staat niet in de lijst met tags", tag)
		}
	}

	opIDs := map[string]string{}
	perTag := map[string]int{}
	paramRe := regexp.MustCompile(`\{([A-Za-z]+)\}`)
	for path, item := range paths {
		if !strings.HasPrefix(path, "/v1/") && path != "/healthz" && path != "/readyz" {
			t.Errorf("pad %s begint niet met /v1/", path)
		}
		pathItem := item.(map[string]any)
		shared := paramNames(pathItem["parameters"])
		for _, m := range methods {
			raw, ok := pathItem[m]
			if !ok {
				continue
			}
			op := raw.(map[string]any)
			where := strings.ToUpper(m) + " " + path
			tags, _ := op["tags"].([]any)
			if len(tags) != 1 || !ownerTags[tags[0].(string)] {
				t.Errorf("%s: precies één eigenaar-tag verwacht, kreeg %v", where, tags)
			} else {
				perTag[tags[0].(string)]++
			}
			id, _ := op["operationId"].(string)
			if id == "" {
				t.Errorf("%s: operationId ontbreekt", where)
			} else if prev, dup := opIDs[id]; dup {
				t.Errorf("operationId %s dubbel: %s en %s", id, prev, where)
			}
			opIDs[id] = where
			if _, ok := op["responses"].(map[string]any); !ok {
				t.Errorf("%s: responses ontbreken", where)
			}
			// Elke {param} in het pad moet als path-parameter gedeclareerd zijn.
			params := paramNames(op["parameters"])
			for k := range shared {
				params[k] = true
			}
			for _, match := range paramRe.FindAllStringSubmatch(path, -1) {
				if !params[match[1]] {
					t.Errorf("%s: path-parameter %s niet gedeclareerd", where, match[1])
				}
			}
		}
	}
	for tag := range ownerTags {
		if perTag[tag] == 0 {
			t.Errorf("geen operaties voor eigenaar %s", tag)
		}
	}

	// Alle lokale $ref's moeten bestaan.
	var refs []string
	collectRefs(spec, &refs)
	sort.Strings(refs)
	for _, ref := range refs {
		if !resolve(spec, ref) {
			t.Errorf("$ref %s bestaat niet", ref)
		}
	}
	if len(refs) < 100 {
		t.Errorf("verdacht weinig $ref's: %d", len(refs))
	}

	// Een komma in een niet-gequote beschrijving binnen { … } maakt van de rest een nieuwe sleutel.
	// Sleutels met een spatie zijn daarom bijna altijd een vergissing.
	var odd []string
	collectOddKeys(spec, "", &odd)
	for _, k := range odd {
		t.Errorf("verdachte sleutel (vergeten aanhalingstekens?): %s", k)
	}
}

func collectOddKeys(v any, path string, out *[]string) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if strings.Contains(k, " ") || strings.HasSuffix(k, ".") {
				*out = append(*out, path+"/"+k)
			}
			collectOddKeys(val, path+"/"+k, out)
		}
	case []any:
		for _, item := range t {
			collectOddKeys(item, path, out)
		}
	}
}

// TestOpenAPICoversRegisteredRoutes controleert dat de routes die cmd/api en auth al
// registreren in het contract staan.
func TestOpenAPICoversRegisteredRoutes(t *testing.T) {
	paths := loadSpec(t)["paths"].(map[string]any)
	for _, route := range []string{"GET /healthz", "GET /readyz", "GET /v1/cloud-keys", "GET /v1/auth/me", "POST /v1/auth/dev/login"} {
		method, path, _ := strings.Cut(route, " ")
		item, ok := paths[path].(map[string]any)
		if !ok || item[strings.ToLower(method)] == nil {
			t.Errorf("route %s ontbreekt in openapi.yaml", route)
		}
	}
}

func paramNames(raw any) map[string]bool {
	out := map[string]bool{}
	list, _ := raw.([]any)
	for _, p := range list {
		m, _ := p.(map[string]any)
		if ref, ok := m["$ref"].(string); ok {
			// #/components/parameters/ClientId → clientId
			name := ref[strings.LastIndex(ref, "/")+1:]
			out[strings.ToLower(name[:1])+name[1:]] = true
			continue
		}
		if m["in"] == "path" {
			out[m["name"].(string)] = true
		}
	}
	return out
}

func collectRefs(v any, out *[]string) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if k == "$ref" {
				if s, ok := val.(string); ok {
					*out = append(*out, s)
				}
				continue
			}
			collectRefs(val, out)
		}
	case []any:
		for _, item := range t {
			collectRefs(item, out)
		}
	}
}

func resolve(spec map[string]any, ref string) bool {
	if !strings.HasPrefix(ref, "#/") {
		return false
	}
	var cur any = spec
	for _, part := range strings.Split(ref[2:], "/") {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		if cur, ok = m[part]; !ok {
			return false
		}
	}
	return true
}

// Elke operatie uit het contract heeft een route in de API: geen pad uit openapi.yaml geeft 404
// omdat een pakket vergeten is hem te registreren.
func TestEveryOperationHasRoute(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{"API_ENV": "dev"}))
	if err != nil {
		t.Fatal(err)
	}
	d, cleanup, err := setup(context.Background(), cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	mux := buildMux(d)
	defer live.Release(d)
	defer trends.Release(d)

	spec := loadSpec(t)
	paths, _ := spec["paths"].(map[string]any)
	paramRe := regexp.MustCompile(`\{[A-Za-z]+\}`)
	var missing []string
	for path, item := range paths {
		concrete := paramRe.ReplaceAllString(path, "00000000-0000-4000-8000-000000000001")
		for _, m := range methods {
			if _, ok := item.(map[string]any)[m]; !ok {
				continue
			}
			req := httptest.NewRequest(strings.ToUpper(m), concrete, nil)
			// De ontwikkel-login bestaat alleen met een database (en nooit in productie).
			if path == "/v1/auth/dev/login" {
				continue
			}
			if _, pattern := mux.Handler(req); pattern == "" {
				missing = append(missing, strings.ToUpper(m)+" "+path)
			}
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("operaties zonder route:\n%s", strings.Join(missing, "\n"))
	}
}
