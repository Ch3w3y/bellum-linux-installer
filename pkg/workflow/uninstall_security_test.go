package workflow

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateBellumPrefixRequiresMarkersAndRejectsUnsafePaths(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	for _, path := range []string{"/", root, filepath.Join(root, "Other")} {
		if err := validateBellumPrefix(path); err == nil {
			t.Fatalf("accepted %q", path)
		}
	}
	prefix := filepath.Join(root, "Bellum")
	if err := os.MkdirAll(filepath.Join(prefix, "drive_c"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := validateBellumPrefix(prefix); err == nil {
		t.Fatal("accepted prefix without registry marker")
	}
	if err := os.WriteFile(filepath.Join(prefix, "system.reg"), []byte("WINE REGISTRY Version 2"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeManifest(prefix, DefaultBoundaries.Files); err != nil {
		t.Fatal(err)
	}
	if err := validateBellumPrefix(prefix); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(prefix, link); err != nil {
		t.Fatal(err)
	}
	if err := validateBellumPrefix(link); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestLauncherAssetsMatchAnySpellingOfThePrefix(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "var", "home", "Games", "Bellum"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "var", "home"), filepath.Join(root, "home")); err != nil {
		t.Fatal(err)
	}
	viaLink := filepath.Join(root, "home", "Games", "Bellum")
	real := filepath.Join(root, "var", "home", "Games", "Bellum")
	if !desktopPointsAt("[Desktop Entry]\nPath="+viaLink+"\n", real) {
		t.Fatal("desktop entry with the /home spelling not matched to the /var/home one")
	}
	if !wrapperPointsAt("WINEPREFIX='"+real+"'\n", viaLink) {
		t.Fatal("wrapper with the physical spelling not matched")
	}
	if desktopPointsAt("Path="+filepath.Join(root, "elsewhere", "Bellum")+"\n", real) {
		t.Fatal("another prefix matched")
	}
}
