//go:build darwin

package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// The Swift helper, prebuilt by build.sh as a universal binary.
//
//go:embed photos/photos-import
var helperBin []byte

const hasPhotos = true

type importItem struct {
	Path  string `json:"path"`
	Video bool   `json:"video"`
}

// importHidden adds the files to Photos as Hidden items in one batch and
// returns their local identifiers.
func importHidden(items []importItem, tmp string) ([]string, error) {
	// The helper goes to the run's temporary folder, which is deleted after the run.
	bin := filepath.Join(tmp, "photos-import")
	if err := os.WriteFile(bin, helperBin, 0o755); err != nil {
		return nil, err
	}
	manifest := filepath.Join(tmp, "manifest.json")
	b, _ := json.Marshal(items)
	if err := os.WriteFile(manifest, b, 0o644); err != nil {
		return nil, err
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(bin, manifest)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("Photos: %s", bytes.TrimSpace(stderr.Bytes()))
	}
	var ids []string
	if err := json.Unmarshal(stdout.Bytes(), &ids); err != nil || len(ids) != len(items) {
		return nil, fmt.Errorf("Photos helper output: %q", stdout.String())
	}
	return ids, nil
}

// startHelium starts Helium in the background with remote debugging.
func startHelium(port int) (running bool, err error) {
	if exec.Command("pgrep", "-x", "Helium").Run() == nil {
		return true, nil
	}
	return false, exec.Command("open", "-g", "-a", "Helium", "--args", fmt.Sprintf("--remote-debugging-port=%d", port)).Run()
}
