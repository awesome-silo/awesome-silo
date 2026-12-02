package pluginmanifest

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Plugin is the subset of a manifest entry kept in the checked-in snapshot.
type Plugin struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Summary      string   `json:"summary"`
	RepoURL      string   `json:"repo_url"`
	Capabilities []string `json:"capabilities"`
}

type Snapshot struct {
	Source  string   `json:"source"`
	Plugins []Plugin `json:"plugins"`
}

// upstreamManifest mirrors only the fields we read from the upstream manifest.
type upstreamManifest struct {
	PluginID     string                `json:"plugin_id"`
	PluginIDAlt  string                `json:"pluginId"`
	Capabilities []upstreamCapability  `json:"capabilities"`
	Presentation *upstreamPresentation `json:"presentation"`
	Plugins      []struct {
		RepoURL  string `json:"repo_url"`
		Manifest struct {
			PluginID     string                `json:"plugin_id"`
			PluginIDAlt  string                `json:"pluginId"`
			Capabilities []upstreamCapability  `json:"capabilities"`
			Presentation *upstreamPresentation `json:"presentation"`
		} `json:"manifest"`
	} `json:"plugins"`
}

type upstreamCapability struct {
	Type           string `json:"type"`
	DisplayName    string `json:"display_name"`
	DisplayNameAlt string `json:"displayName"`
	Description    string `json:"description"`
}

type upstreamPresentation struct {
	DisplayName    string `json:"display_name"`
	DisplayNameAlt string `json:"displayName"`
	Summary        string `json:"summary"`
	SourceURL      string `json:"source_url"`
	SourceURLAlt   string `json:"sourceUrl"`
	HomepageURL    string `json:"homepage_url"`
	HomepageURLAlt string `json:"homepageUrl"`
}

func Parse(source string, data []byte) (*Snapshot, error) {
	var upstream upstreamManifest
	if err := json.Unmarshal(data, &upstream); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}

	snapshot := &Snapshot{Source: source}
	addPlugin := func(pluginID, repoURL string, capabilities []upstreamCapability, presentation *upstreamPresentation) error {
		if pluginID == "" {
			return fmt.Errorf("manifest entry for %q has no plugin_id", repoURL)
		}
		if repoURL == "" && presentation != nil {
			repoURL = firstNonEmpty(presentation.SourceURL, presentation.SourceURLAlt)
			if repoURL == "" {
				repoURL = firstNonEmpty(presentation.HomepageURL, presentation.HomepageURLAlt)
			}
		}
		if repoURL == "" {
			return fmt.Errorf("manifest plugin %q has no repo_url or presentation source/homepage URL", pluginID)
		}
		if !strings.HasPrefix(repoURL, "https://") {
			return fmt.Errorf("manifest plugin %q has a repo_url that is not https: %q", pluginID, repoURL)
		}

		plugin := Plugin{ID: pluginID, RepoURL: repoURL}
		for _, capability := range capabilities {
			plugin.Capabilities = append(plugin.Capabilities, capability.Type)
		}
		if presentation != nil {
			plugin.Name = firstNonEmpty(presentation.DisplayName, presentation.DisplayNameAlt)
			plugin.Summary = presentation.Summary
		}
		if len(capabilities) > 0 {
			if plugin.Name == "" {
				plugin.Name = firstNonEmpty(capabilities[0].DisplayName, capabilities[0].DisplayNameAlt)
			}
			if plugin.Summary == "" {
				plugin.Summary = capabilities[0].Description
			}
		}
		if plugin.Name == "" {
			plugin.Name = pluginID
		}
		snapshot.Plugins = append(snapshot.Plugins, plugin)
		return nil
	}

	pluginID := firstNonEmpty(upstream.PluginID, upstream.PluginIDAlt)
	if pluginID != "" {
		if err := addPlugin(pluginID, repositoryURLFromManifest(source), upstream.Capabilities, upstream.Presentation); err != nil {
			return nil, err
		}
	}
	for _, entry := range upstream.Plugins {
		m := entry.Manifest
		pluginID := firstNonEmpty(m.PluginID, m.PluginIDAlt)
		if err := addPlugin(pluginID, entry.RepoURL, m.Capabilities, m.Presentation); err != nil {
			return nil, err
		}
	}
	sort.Slice(snapshot.Plugins, func(i, j int) bool { return snapshot.Plugins[i].ID < snapshot.Plugins[j].ID })
	return snapshot, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func repositoryURLFromManifest(source string) string {
	const prefix = "https://raw.githubusercontent.com/"
	if !strings.HasPrefix(source, prefix) {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(source, prefix), "/")
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return "https://github.com/" + parts[0] + "/" + parts[1]
}
