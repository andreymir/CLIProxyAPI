package openai

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestForkTailorCodexClientCatalogRules(t *testing.T) {
	entry := func(slug, visibility string) map[string]any {
		return map[string]any{"slug": slug, "visibility": visibility}
	}
	catalog := map[string]any{"models": []map[string]any{
		entry("gpt-6.3-astra", "list"),
		entry("gpt-6.2-astra", "list"),
		entry("gpt-6-astra", "list"),
		entry("gpt-5.6-sol", "list"),
		entry("gpt-6-sol", "list"),
		entry("gpt-6.2-sol", "list"),
		entry("gpt-6.1-sol", "list"),
		entry("gpt-6-luna", "list"),
		entry("gpt-6-chat-thinking", "hide"),
		entry("gpt-reserve", "hide"),
		entry("codex-auto-review", "hide"),
		entry("gpt-5.5", "list"),
		entry("claude-opus-5-5", "list"),
		entry("shared-model", "list"),
	}}
	providers := map[string][]string{
		"claude-opus-5-5": {"claude"},
		"shared-model":    {"claude", "codex"},
	}

	got := forkTailorCodexClientCatalog(catalog, func(id string) []string { return providers[id] })

	want := map[string]string{
		"gpt-6.3-astra":       "list",
		"gpt-6.2-astra":       "list",
		"gpt-6-astra":         "hide",
		"gpt-6.2-sol":         "list",
		"gpt-6.1-sol":         "list",
		"gpt-6-sol":           "hide",
		"gpt-5.6-sol":         "hide",
		"gpt-6-luna":          "list",
		"gpt-6-chat-thinking": "hide",
		"gpt-reserve":         "hide",
		"codex-auto-review":   "hide",
		"gpt-5.5":             "list",
		"shared-model":        "list",
	}
	models := got["models"].([]map[string]any)
	if len(models) != len(want) {
		t.Fatalf("got %d models, want %d: %v", len(models), len(want), models)
	}
	for _, m := range models {
		slug := m["slug"].(string)
		if wantVisibility, ok := want[slug]; !ok {
			t.Errorf("unexpected model %q", slug)
		} else if m["visibility"] != wantVisibility {
			t.Errorf("%s visibility = %v, want %s", slug, m["visibility"], wantVisibility)
		}
	}
}

func TestForkCodexClientCatalogEndpointDropsClaudeAndHidesOldVersions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	modelRegistry := registry.GetGlobalRegistry()
	codexModels := []*registry.ModelInfo{
		{ID: "gpt-6.3-astra"}, {ID: "gpt-6.2-astra"}, {ID: "gpt-6-astra"},
		{ID: "gpt-6.2-sol"}, {ID: "gpt-6.1-sol"}, {ID: "gpt-6-sol"},
	}
	modelRegistry.RegisterClient("fork-catalog-codex", "codex", codexModels)
	modelRegistry.RegisterClient("fork-catalog-claude", "claude", []*registry.ModelInfo{{ID: "claude-fork-catalog"}})
	t.Cleanup(func() {
		modelRegistry.UnregisterClient("fork-catalog-codex")
		modelRegistry.UnregisterClient("fork-catalog-claude")
	})
	handler := NewOpenAIAPIHandler(handlers.NewBaseAPIHandlers(&config.SDKConfig{}, auth.NewManager(nil, nil, nil)))
	router := gin.New()
	router.GET("/v1/models", handler.OpenAIModels)

	get := func(path string) []byte {
		t.Helper()
		writer := httptest.NewRecorder()
		router.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, path, nil))
		if writer.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, writer.Code, writer.Body.String())
		}
		return writer.Body.Bytes()
	}

	var catalog struct {
		Models []struct {
			Slug       string `json:"slug"`
			Visibility string `json:"visibility"`
		} `json:"models"`
	}
	if errUnmarshal := json.Unmarshal(get("/v1/models?client_version=0.177.3"), &catalog); errUnmarshal != nil {
		t.Fatalf("decode catalog: %v", errUnmarshal)
	}
	visibility := map[string]string{}
	for _, m := range catalog.Models {
		visibility[m.Slug] = m.Visibility
	}
	if _, ok := visibility["claude-fork-catalog"]; ok {
		t.Error("Codex client catalog lists a Claude-only model")
	}
	for slug, want := range map[string]string{
		"gpt-6.3-astra": "list", "gpt-6.2-astra": "list", "gpt-6-astra": "hide",
		"gpt-6.2-sol": "list", "gpt-6.1-sol": "list", "gpt-6-sol": "hide",
	} {
		if got, ok := visibility[slug]; !ok {
			t.Errorf("catalog lacks %s", slug)
		} else if got != want {
			t.Errorf("%s visibility = %q, want %q", slug, got, want)
		}
	}

	// The ordinary model list is unchanged: Claude stays available to Claude Code.
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if errUnmarshal := json.Unmarshal(get("/v1/models"), &list); errUnmarshal != nil {
		t.Fatalf("decode model list: %v", errUnmarshal)
	}
	found := false
	for _, m := range list.Data {
		found = found || m.ID == "claude-fork-catalog"
	}
	if !found {
		t.Error("ordinary /v1/models dropped the Claude model")
	}
}
