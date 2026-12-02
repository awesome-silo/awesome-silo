package main

import (
	"encoding/json"
	"fmt"
	"github.com/awesome-silo/awesome-silo/internal/pluginmanifest"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const maxManifestBytes = 20 << 20

// Manifest configures one remote plugin manifest in plugins.yaml.
type Manifest struct {
	ID                 string   `yaml:"id"`
	Tier               string   `yaml:"tier"`
	Category           string   `yaml:"category"`
	URL                string   `yaml:"url"`
	UnsupportedPlugins []string `yaml:"unsupported_plugins"`
	Source             string   `yaml:"-"` // file the manifest is declared in
}

func (m Manifest) snapshotPath(dir string) string {
	return filepath.Join(dir, m.ID+".json")
}

type manifestSnapshot = pluginmanifest.Snapshot

func fetchManifest(url string) ([]byte, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", url, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s: %s", url, response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", url, err)
	}
	if len(data) > maxManifestBytes {
		return nil, fmt.Errorf("fetch %s: response exceeds %d bytes", url, maxManifestBytes)
	}
	return data, nil
}

// updateManifestSnapshot writes the snapshot for manifest into dir, reading the
// upstream JSON from fromDir/<id>.json when fromDir is set and from its URL otherwise.
func updateManifestSnapshot(manifest Manifest, dir, fromDir string) error {
	var data []byte
	var err error
	if fromDir != "" {
		data, err = os.ReadFile(filepath.Join(fromDir, manifest.ID+".json"))
	} else {
		data, err = fetchManifest(manifest.URL)
	}
	if err != nil {
		return err
	}

	snapshot, err := pluginmanifest.Parse(manifest.URL, data)
	if err != nil {
		return fmt.Errorf("%s manifest: %w", manifest.ID, err)
	}
	encoded, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := manifest.snapshotPath(dir)
	if err := os.WriteFile(path, append(encoded, '\n'), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	fmt.Printf("Wrote %d %s plugins to %s\n", len(snapshot.Plugins), manifest.Tier, path)
	return nil
}

func loadManifestSnapshot(path string) (*manifestSnapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read official manifest snapshot %s (create it with `go run ./cmd/generate-plugins -update-manifests`): %w", path, err)
	}
	var snapshot manifestSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &snapshot, nil
}

// manifestPlugins converts a snapshot to plugin entries of the manifest's tier,
// placing each by the first of its capabilities that has a configured category,
// or else by the manifest's fallback category.
func manifestPlugins(snapshot *manifestSnapshot, manifest Manifest, categories map[string]string) ([]Plugin, error) {
	plugins := make([]Plugin, 0, len(snapshot.Plugins))
	unsupported := make(map[string]struct{}, len(manifest.UnsupportedPlugins))
	for _, id := range manifest.UnsupportedPlugins {
		unsupported[id] = struct{}{}
	}
	for _, entry := range snapshot.Plugins {
		category := ""
		for _, capability := range entry.Capabilities {
			if mapped, ok := categories[capability]; ok {
				category = mapped
				break
			}
		}
		if category == "" {
			category = manifest.Category
		}
		if category == "" {
			return nil, fmt.Errorf("%s plugin %q has no capability mapped in capability_categories and its manifest %q has no fallback category (capabilities: %v)", manifest.Tier, entry.ID, manifest.ID, entry.Capabilities)
		}
		_, isUnsupported := unsupported[entry.ID]
		delete(unsupported, entry.ID)
		plugins = append(plugins, Plugin{
			ID:          entry.ID,
			Name:        entry.Name,
			Description: entry.Summary,
			Category:    category,
			Tier:        manifest.Tier,
			URL:         entry.RepoURL,
			OSS:         entry.RepoURL,
			Unsupported: isUnsupported,
		})
	}
	if len(unsupported) > 0 {
		for _, id := range manifest.UnsupportedPlugins {
			if _, ok := unsupported[id]; ok {
				return nil, fmt.Errorf("%s manifest %q marks unknown plugin ID %q unsupported", manifest.Tier, manifest.ID, id)
			}
		}
	}
	return plugins, nil
}

// validateManifests checks that manifest IDs are unique and that manifests
// declared in plugins.d files use only the "other" tier.
func validateManifests(manifests []Manifest, extras []*file, paths []string) error {
	ids := make(map[string]string, len(manifests))
	for _, manifest := range manifests {
		if previous, dup := ids[manifest.ID]; dup {
			return fmt.Errorf("manifest id %q is declared in both %s and %s", manifest.ID, previous, manifest.Source)
		}
		ids[manifest.ID] = manifest.Source
	}
	for i, extra := range extras {
		for _, manifest := range extra.Manifests {
			if manifest.Tier != "other" {
				return fmt.Errorf("%s: manifest %q has tier %q; manifests in plugins.d can only use tier \"other\"", paths[i], manifest.ID, manifest.Tier)
			}
		}
	}
	return nil
}

// updateManifestSnapshots refreshes every snapshot and removes snapshots that no
// manifest refers to. A failure to refresh an "other" manifest keeps its previous
// snapshot, so one author's broken URL cannot block the daily refresh.
func updateManifestSnapshots(manifests []Manifest, dir, fromDir string) error {
	keep := make(map[string]struct{}, len(manifests))
	for _, manifest := range manifests {
		keep[manifest.ID+".json"] = struct{}{}
		if err := updateManifestSnapshot(manifest, dir, fromDir); err != nil {
			if manifest.Tier != "other" {
				return err
			}
			fmt.Fprintf(os.Stderr, "warning: keeping the previous snapshot of %s (%s): %v\n", manifest.ID, manifest.Source, err)
		}
	}

	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if _, ok := keep[entry.Name()]; !ok && filepath.Ext(entry.Name()) == ".json" {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
			fmt.Printf("Removed unused snapshot %s\n", entry.Name())
		}
	}
	return nil
}
