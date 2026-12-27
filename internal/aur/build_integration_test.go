//go:build integration

package aur

import (
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"archconf/internal/pacman"
)

// TestIntegrationBuildSmallAURPackage clones and builds a tiny AUR package
// without installing it. Run it with:
//
//	go test -tags integration ./internal/aur -run TestIntegrationBuildSmallAURPackage -v
func TestIntegrationBuildSmallAURPackage(t *testing.T) {
	for _, tool := range []string{"git", "makepkg"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available: %v", tool, err)
		}
	}

	backend, err := pacman.Open(io.Discard)
	if err != nil {
		t.Skipf("libalpm unavailable: %v", err)
	}
	defer func() { _ = backend.Close() }()

	root := t.TempDir()
	unit := buildUnit{Base: "pipes.sh", Names: []string{"pipes.sh"}}

	dir, outDir, err := prepareUnit(root, unit, nil, io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("prepareUnit() error: %v", err)
	}

	files, err := buildUnitFiles(dir, outDir, unit, pacmanRepo{backend: backend}, nil, io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("buildUnitFiles() error: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("buildUnitFiles() returned no package files")
	}
	for _, file := range files {
		base := filepath.Base(file)
		t.Logf("built %s", base)
		if !strings.HasPrefix(base, "pipes.sh-") {
			t.Errorf("unexpected package file %s", file)
		}
	}
}
