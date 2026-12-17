package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLocateWorkspaceConfigFileInParentDirectory(t *testing.T) {
	root := t.TempDir()
	workingDirectory := filepath.Join(root, "nested", "directory")
	if err := os.MkdirAll(workingDirectory, 0700); err != nil {
		t.Fatalf("Failed to create working directory: %v", err)
	}

	want := filepath.Join(root, rcFileName)
	if err := os.WriteFile(want, nil, 0600); err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}
	t.Chdir(workingDirectory)

	got, err := LocateWorkspaceConfigFile()
	if err != nil {
		t.Fatalf("LocateWorkspaceConfigFile failed unexpectedly: %v", err)
	}
	if got != want {
		t.Fatalf("LocateWorkspaceConfigFile returned %q, want %q", got, want)
	}
}

func TestLocateWorkspaceConfigFileFromDir(t *testing.T) {
	t.Run("absolute dir", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, "nested", "directory")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatalf("Failed to create directory: %v", err)
		}

		want := filepath.Join(root, rcFileName)
		if err := os.WriteFile(want, nil, 0600); err != nil {
			t.Fatalf("Failed to write config file: %v", err)
		}
		t.Chdir(t.TempDir())

		got, err := LocateWorkspaceConfigFileFromDir(dir)
		if err != nil {
			t.Fatalf("LocateWorkspaceConfigFileFromDir failed unexpectedly: %v", err)
		}
		if got != want {
			t.Fatalf("LocateWorkspaceConfigFileFromDir returned %q, want %q", got, want)
		}
	})

	t.Run("empty dir", func(t *testing.T) {
		workingDirectory := t.TempDir()
		if err := os.WriteFile(filepath.Join(workingDirectory, rcFileName), nil, 0600); err != nil {
			t.Fatalf("Failed to write config file: %v", err)
		}
		t.Chdir(workingDirectory)

		if got, err := LocateWorkspaceConfigFileFromDir(""); err == nil {
			t.Fatalf("LocateWorkspaceConfigFileFromDir(\"\") succeeded with %q, want error", got)
		}
	})

	t.Run("relative subdirectory finds ancestor above cwd", func(t *testing.T) {
		root := t.TempDir()
		parent := filepath.Join(root, "parent")
		if err := os.MkdirAll(filepath.Join(parent, "sub"), 0700); err != nil {
			t.Fatalf("Failed to create directories: %v", err)
		}
		want := filepath.Join(root, rcFileName)
		if err := os.WriteFile(want, nil, 0600); err != nil {
			t.Fatalf("Failed to write config file: %v", err)
		}
		t.Chdir(parent)

		got, err := LocateWorkspaceConfigFileFromDir("sub")
		if err != nil {
			t.Fatalf("LocateWorkspaceConfigFileFromDir failed unexpectedly: %v", err)
		}
		if got != want {
			t.Fatalf("LocateWorkspaceConfigFileFromDir returned %q, want %q", got, want)
		}
	})

	t.Run("relative sibling does not walk through cwd", func(t *testing.T) {
		root := t.TempDir()
		cwd := filepath.Join(root, "cwd")
		other := filepath.Join(root, "other")
		if err := os.MkdirAll(cwd, 0700); err != nil {
			t.Fatalf("Failed to create cwd: %v", err)
		}
		if err := os.MkdirAll(other, 0700); err != nil {
			t.Fatalf("Failed to create other: %v", err)
		}
		if err := os.WriteFile(filepath.Join(cwd, rcFileName), nil, 0600); err != nil {
			t.Fatalf("Failed to write config file: %v", err)
		}
		t.Chdir(cwd)

		got, err := LocateWorkspaceConfigFileFromDir(filepath.Join("..", "other"))
		if err != nil {
			t.Fatalf("LocateWorkspaceConfigFileFromDir failed unexpectedly: %v", err)
		}
		if got != "" {
			t.Fatalf("LocateWorkspaceConfigFileFromDir returned %q, want empty string", got)
		}
	})
}
