package openai

// Fork patch: tailor the Codex client catalog served at /v1/models?client_version=.
//
//  1. Drop models that only Claude serves. The fork's Claude OAuth gate accepts
//     only Claude Code clients, so the Codex app can never use them.
//  2. Keep only the newest forkCodexFamilyKeep versions of each listed
//     gpt-<version>-<name> family (Sol, Astra, Terra, Luna, ...) in the picker.
//     Older versions are marked hidden, not removed, so requests that name them
//     still resolve.
//
// It runs only in the HTTP handler, so upstream unit tests of
// codexClientModelsResponse keep exercising the unmodified catalog builder.

import (
	"sort"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/regexp"
)

const forkCodexFamilyKeep = 2

var forkCodexFamilySlug = regexp.MustCompile(`^gpt-(\d+)(?:\.(\d+))?-([a-z]+)$`)

func forkTailorCodexClientCatalog(catalog map[string]any, providersForModel func(string) []string) map[string]any {
	models, ok := catalog["models"].([]map[string]any)
	if !ok {
		return catalog
	}

	kept := make([]map[string]any, 0, len(models))
	for _, entry := range models {
		slug, _ := entry["slug"].(string)
		if providersForModel != nil && forkOnlyClaudeServes(providersForModel(slug)) {
			continue
		}
		kept = append(kept, entry)
	}

	type member struct {
		entry        map[string]any
		major, minor int
	}
	families := map[string][]member{}
	for _, entry := range kept {
		if visibility, _ := entry["visibility"].(string); visibility == "hide" {
			continue
		}
		slug, _ := entry["slug"].(string)
		match := forkCodexFamilySlug.FindStringSubmatch(slug)
		if match == nil {
			continue
		}
		major, _ := strconv.Atoi(match[1])
		minor := 0
		if match[2] != "" {
			minor, _ = strconv.Atoi(match[2])
		}
		families[match[3]] = append(families[match[3]], member{entry: entry, major: major, minor: minor})
	}
	for _, members := range families {
		sort.SliceStable(members, func(i, j int) bool {
			if members[i].major != members[j].major {
				return members[i].major > members[j].major
			}
			return members[i].minor > members[j].minor
		})
		for _, old := range members[min(forkCodexFamilyKeep, len(members)):] {
			old.entry["visibility"] = "hide"
		}
	}

	catalog["models"] = kept
	return catalog
}

func forkOnlyClaudeServes(providers []string) bool {
	if len(providers) == 0 {
		return false
	}
	for _, provider := range providers {
		if !strings.EqualFold(strings.TrimSpace(provider), "claude") {
			return false
		}
	}
	return true
}
