package core

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bazelbuild/bazelisk/config"
	"github.com/bazelbuild/bazelisk/platforms"
)

func TestMakeBazelCmdSetsBazeliskEnvironment(t *testing.T) {
	t.Setenv(bazeliskEnv, "")
	selfPath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}

	cfg := config.Static(map[string]string{skipWrapperEnv: "true"})
	cmd, err := makeBazelCmd(selfPath, nil, nil, nil, cfg)
	if err != nil {
		t.Fatalf("makeBazelCmd failed: %v", err)
	}

	want := bazeliskEnv + "=" + selfPath
	for _, entry := range cmd.Environ() {
		if entry == want {
			return
		}
	}
	t.Errorf("child environment does not contain %q", want)
}

func TestGetBazelVersionFromFileInParentDirectory(t *testing.T) {
	root := t.TempDir()
	workingDirectory := filepath.Join(root, "nested", "directory")
	if err := os.MkdirAll(workingDirectory, 0700); err != nil {
		t.Fatalf("Failed to create working directory: %v", err)
	}
	want := "8.5.0"
	if err := os.WriteFile(filepath.Join(root, ".bazelversion"), []byte(want), 0600); err != nil {
		t.Fatalf("Failed to write .bazelversion: %v", err)
	}
	t.Chdir(workingDirectory)

	got, err := GetBazelVersion(config.Null())
	if err != nil {
		t.Fatalf("GetBazelVersion failed unexpectedly: %v", err)
	}
	if got != want {
		t.Fatalf("GetBazelVersion returned %q, want %q", got, want)
	}
}

func TestMaybeDelegateToNoWrapper(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "TestMaybeDelegateToNoWrapper")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	os.MkdirAll(tmpDir, os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "WORKSPACE"), []byte(""), 0600)
	os.WriteFile(filepath.Join(tmpDir, "BUILD"), []byte(""), 0600)

	entrypoint := maybeDelegateToWrapperFromDir("bazel_real", tmpDir, config.Null())
	expected := "bazel_real"

	if entrypoint != expected {
		t.Fatalf("Expected to delegate bazel to %q, but got %q", expected, entrypoint)
	}
}

func TestMaybeDelegateToNoNonExecutableWrapper(t *testing.T) {
	// It's not guaranteed that `tools/bazel` is executable on the
	// Windows host running this test. Thus the test is skipped on
	// this platform to guarantee consistent results.
	if runtime.GOOS == "windows" {
		return
	}

	tmpDir, err := os.MkdirTemp("", "TestMaybeDelegateToNoNonExecutableWrapper")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	os.MkdirAll(tmpDir, os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "WORKSPACE"), []byte(""), 0600)
	os.WriteFile(filepath.Join(tmpDir, "BUILD"), []byte(""), 0600)

	os.MkdirAll(filepath.Join(tmpDir, "tools"), os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel"), []byte(""), 0600)

	entrypoint := maybeDelegateToWrapperFromDir("bazel_real", tmpDir, config.Null())
	expected := "bazel_real"

	if entrypoint != expected {
		t.Fatalf("Expected to delegate bazel to %q, but got %q", expected, entrypoint)
	}
}

func TestMaybeDelegateToOsAndArchSpecificWrapper(t *testing.T) {
	var tmpDir, err = os.MkdirTemp("", "TestMaybeDelegateToOsAndArchSpecificWrapper")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	osName, err := platforms.DetermineOperatingSystem()
	if err != nil {
		log.Fatal(err)
	}
	arch, err := platforms.DetermineArchitecture(osName, platforms.DarwinArm64MinVersion)
	if err != nil {
		log.Fatal(err)
	}

	ext := platforms.DetermineExecutableFilenameSuffix()

	os.MkdirAll(tmpDir, os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "WORKSPACE"), []byte(""), 0600)
	os.WriteFile(filepath.Join(tmpDir, "BUILD"), []byte(""), 0600)

	os.MkdirAll(filepath.Join(tmpDir, "tools"), os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel."+osName+"-"+arch+ext), []byte(""), 0700)
	// Also create the standard wrapper to ensure we prefer the os/arch-specific wrapper.
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel"+ext), []byte(""), 0700)
	// Also create the plaform-specific wrapper to ensure we prefer the os/arch-specific wrapper.
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel."+arch+ext), []byte(""), 0700)

	entrypoint := maybeDelegateToWrapperFromDir("bazel_real", tmpDir, config.Null())
	expected := filepath.Join(tmpDir, "tools", "bazel."+osName+"-"+arch+ext)

	if entrypoint != expected {
		t.Fatalf("Expected to delegate bazel to %q, but got %q", expected, entrypoint)
	}
}

func TestMaybeDelegateToArchSpecificWrapper(t *testing.T) {
	var tmpDir, err = os.MkdirTemp("", "TestMaybeDelegateToArchSpecificWrapper")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	osName, err := platforms.DetermineOperatingSystem()
	if err != nil {
		log.Fatal(err)
	}
	arch, err := platforms.DetermineArchitecture(osName, platforms.DarwinArm64MinVersion)
	if err != nil {
		log.Fatal(err)
	}

	ext := platforms.DetermineExecutableFilenameSuffix()

	os.MkdirAll(tmpDir, os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "WORKSPACE"), []byte(""), 0600)
	os.WriteFile(filepath.Join(tmpDir, "BUILD"), []byte(""), 0600)

	os.MkdirAll(filepath.Join(tmpDir, "tools"), os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel."+arch+ext), []byte(""), 0700)
	// Also create the standard wrapper to ensure we prefer the arch-specific wrapper.
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel"+ext), []byte(""), 0700)

	entrypoint := maybeDelegateToWrapperFromDir("bazel_real", tmpDir, config.Null())
	expected := filepath.Join(tmpDir, "tools", "bazel."+arch+ext)

	if entrypoint != expected {
		t.Fatalf("Expected to delegate bazel to %q, but got %q", expected, entrypoint)
	}
}

func TestMaybeDelegateToStandardWrapper(t *testing.T) {
	var tmpDir, err = os.MkdirTemp("", "TestMaybeDelegateToStandardWrapper")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	ext := platforms.DetermineExecutableFilenameSuffix()

	os.MkdirAll(tmpDir, os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "WORKSPACE"), []byte(""), 0600)
	os.WriteFile(filepath.Join(tmpDir, "BUILD"), []byte(""), 0600)

	os.MkdirAll(filepath.Join(tmpDir, "tools"), os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel"+ext), []byte(""), 0700)

	entrypoint := maybeDelegateToWrapperFromDir("bazel_real", tmpDir, config.Null())
	expected := filepath.Join(tmpDir, "tools", "bazel"+ext)

	if entrypoint != expected {
		t.Fatalf("Expected to delegate bazel to %q, but got %q", expected, entrypoint)
	}
}

func TestMaybeDelegateToPowershellWrapper(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "TestMaybeDelegateToPowershellWrapper")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	os.MkdirAll(tmpDir, os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "WORKSPACE"), []byte(""), 0600)
	os.WriteFile(filepath.Join(tmpDir, "BUILD"), []byte(""), 0600)

	os.MkdirAll(filepath.Join(tmpDir, "tools"), os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel.ps1"), []byte(""), 0700)

	entrypoint := maybeDelegateToWrapperFromDir("bazel_real", tmpDir, config.Null())
	expected := filepath.Join(tmpDir, "tools", "bazel.ps1")

	// Only windows platforms use powershell wrappers
	if runtime.GOOS != "windows" {
		expected = "bazel_real"
	}

	if entrypoint != expected {
		t.Fatalf("Expected to delegate bazel to %q, but got %q", expected, entrypoint)
	}
}

func TestMaybeDelegateToBatchWrapper(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "TestMaybeDelegateToBatchWrapper")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	os.MkdirAll(tmpDir, os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "WORKSPACE"), []byte(""), 0600)
	os.WriteFile(filepath.Join(tmpDir, "BUILD"), []byte(""), 0600)

	os.MkdirAll(filepath.Join(tmpDir, "tools"), os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel.bat"), []byte(""), 0700)

	entrypoint := maybeDelegateToWrapperFromDir("bazel_real", tmpDir, config.Null())
	expected := filepath.Join(tmpDir, "tools", "bazel.bat")

	// Only windows platforms use batch wrappers
	if runtime.GOOS != "windows" {
		expected = "bazel_real"
	}

	if entrypoint != expected {
		t.Fatalf("Expected to delegate bazel to %q, but got %q", expected, entrypoint)
	}
}

func TestMaybeDelegateToPowershellOverBatchWrapper(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "TestMaybeDelegateToPowershellOverBatchWrapper")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	os.MkdirAll(tmpDir, os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "WORKSPACE"), []byte(""), 0600)
	os.WriteFile(filepath.Join(tmpDir, "BUILD"), []byte(""), 0600)

	os.MkdirAll(filepath.Join(tmpDir, "tools"), os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel.ps1"), []byte(""), 0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel.bat"), []byte(""), 0700)

	entrypoint := maybeDelegateToWrapperFromDir("bazel_real", tmpDir, config.Null())
	expected := filepath.Join(tmpDir, "tools", "bazel.ps1")

	// Only windows platforms use powershell or batch wrappers
	if runtime.GOOS != "windows" {
		expected = "bazel_real"
	}

	if entrypoint != expected {
		t.Fatalf("Expected to delegate bazel to %q, but got %q", expected, entrypoint)
	}
}

func TestMaybeDelegateToPowershellOverNoExtensionWrapper(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "TestMaybeDelegateToPowershellOverBatchWrapper")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	os.MkdirAll(tmpDir, os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "WORKSPACE"), []byte(""), 0600)
	os.WriteFile(filepath.Join(tmpDir, "BUILD"), []byte(""), 0600)

	os.MkdirAll(filepath.Join(tmpDir, "tools"), os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel.ps1"), []byte(""), 0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel"), []byte(""), 0700)

	entrypoint := maybeDelegateToWrapperFromDir("bazel_real", tmpDir, config.Null())

	// On Windows a PowerShell script should be chosen over the wrapper without an extension
	var expected string
	if runtime.GOOS == "windows" {
		expected = filepath.Join(tmpDir, "tools", "bazel.ps1")
	} else {
		expected = filepath.Join(tmpDir, "tools", "bazel")
	}

	if entrypoint != expected {
		t.Fatalf("Expected to delegate bazel to %q, but got %q", expected, entrypoint)
	}
}

func TestMaybeDelegateToBatchOverNoExtensionWrapper(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "TestMaybeDelegateToPowershellOverBatchWrapper")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	os.MkdirAll(tmpDir, os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "WORKSPACE"), []byte(""), 0600)
	os.WriteFile(filepath.Join(tmpDir, "BUILD"), []byte(""), 0600)

	os.MkdirAll(filepath.Join(tmpDir, "tools"), os.ModeDir|0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel.bat"), []byte(""), 0700)
	os.WriteFile(filepath.Join(tmpDir, "tools", "bazel"), []byte(""), 0700)

	entrypoint := maybeDelegateToWrapperFromDir("bazel_real", tmpDir, config.Null())

	// On Windows a batch script should be chosen over the wrapper without an extension
	var expected string
	if runtime.GOOS == "windows" {
		expected = filepath.Join(tmpDir, "tools", "bazel.bat")
	} else {
		expected = filepath.Join(tmpDir, "tools", "bazel")
	}

	if entrypoint != expected {
		t.Fatalf("Expected to delegate bazel to %q, but got %q", expected, entrypoint)
	}
}

// Completion Tests

func TestIsCompletionCommand(t *testing.T) {
	testCases := []struct {
		name     string
		args     []string
		expected bool
	}{
		{
			name:     "completion bash",
			args:     []string{"completion", "bash"},
			expected: true,
		},
		{
			name:     "completion fish",
			args:     []string{"completion", "fish"},
			expected: true,
		},
		{
			name:     "flags before completion",
			args:     []string{"--some-flag", "completion", "bash"},
			expected: true,
		},
		{
			name:     "not completion command",
			args:     []string{"build", "//..."},
			expected: false,
		},
		{
			name:     "completion not first non-flag",
			args:     []string{"build", "completion"},
			expected: false,
		},
		{
			name:     "empty args",
			args:     []string{},
			expected: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := isCompletionCommand(tc.args)
			if result != tc.expected {
				t.Errorf("isCompletionCommand(%v) = %v, want %v", tc.args, result, tc.expected)
			}
		})
	}
}

func TestDisableCompletionConfig(t *testing.T) {
	testCases := []struct {
		name           string
		args           []string
		configValue    string
		shouldIntercept bool
	}{
		{
			name:           "completion intercepted by default",
			args:           []string{"completion", "bash"},
			configValue:    "",
			shouldIntercept: true,
		},
		{
			name:           "completion disabled with config",
			args:           []string{"completion", "bash"},
			configValue:    "1",
			shouldIntercept: false,
		},
		{
			name:           "completion disabled with any non-empty value",
			args:           []string{"completion", "zsh"},
			configValue:    "true",
			shouldIntercept: false,
		},
		{
			name:           "non-completion command unaffected",
			args:           []string{"build", "//..."},
			configValue:    "",
			shouldIntercept: false,
		},
		{
			name:           "non-completion command unaffected with config",
			args:           []string{"build", "//..."},
			configValue:    "1",
			shouldIntercept: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Static(map[string]string{
				"BAZELISK_DISABLE_COMPLETION": tc.configValue,
			})
			result := isCompletionCommand(tc.args) && cfg.Get("BAZELISK_DISABLE_COMPLETION") == ""
			if result != tc.shouldIntercept {
				t.Errorf("completion interception for args=%v, BAZELISK_DISABLE_COMPLETION=%q: got %v, want %v",
					tc.args, tc.configValue, result, tc.shouldIntercept)
			}
		})
	}
}

func TestConstructInstallerURL(t *testing.T) {
	testCases := []struct {
		name        string
		baseURL     string
		formatURL   string
		version     string
		config      config.Config
		expectError bool
	}{
		{
			name:      "GitHub default",
			baseURL:   "",
			formatURL: "",
			version:   "8.1.1",
			config:    config.Null(),
		},
		{
			name:      "Custom base URL",
			baseURL:   "https://example.com/bazel",
			formatURL: "",
			version:   "8.1.1",
			config:    config.Null(),
		},
		{
			name:        "Both baseURL and formatURL",
			baseURL:     "https://example.com/bazel",
			formatURL:   "https://mirror.com/bazel-%v-installer-%o-%m.sh",
			version:     "8.1.1",
			config:      config.Null(),
			expectError: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := constructInstallerURL(tc.baseURL, tc.formatURL, tc.version, tc.config)

			if tc.expectError {
				if err == nil {
					t.Errorf("constructInstallerURL() expected error but got none")
				}
				return
			}

			if err != nil {
				t.Errorf("constructInstallerURL() unexpected error: %v", err)
				return
			}

			// Dynamically compute expected installer filename based on current platform
			installerFile, err := platforms.DetermineBazelInstallerFilename(tc.version, tc.config)
			if err != nil {
				t.Fatalf("failed to determine installer filename: %v", err)
			}
			var expected string
			if tc.baseURL == "" && tc.formatURL == "" {
				expected = fmt.Sprintf("https://github.com/bazelbuild/bazel/releases/download/%s/%s", tc.version, installerFile)
			} else if tc.baseURL != "" {
				expected = fmt.Sprintf("%s/%s/%s", tc.baseURL, tc.version, installerFile)
			} else {
				// formatURL case is not covered here; skip expectation validation.
			}

			if expected != "" && result != expected {
				t.Errorf("constructInstallerURL() = %v, want %v", result, expected)
			}
		})
	}
}

func TestExtractZipFromInstaller(t *testing.T) {
	// Create a mock installer script with embedded zip
	scriptContent := `#!/bin/bash
echo "This is a bazel installer script"
exit 0
`
	// Create a mock zip file
	var zipBuffer bytes.Buffer
	zipWriter := zip.NewWriter(&zipBuffer)

	// Add a test file to the zip
	testFile, err := zipWriter.Create("test.txt")
	if err != nil {
		t.Fatalf("Failed to create test file in zip: %v", err)
	}
	testFile.Write([]byte("test content"))
	zipWriter.Close()

	// Combine script and zip
	installerContent := append([]byte(scriptContent), zipBuffer.Bytes()...)

	zipData, err := extractZipFromInstaller(installerContent)
	if err != nil {
		t.Errorf("extractZipFromInstaller() error: %v", err)
		return
	}

	// Verify the extracted zip data
	zipReader, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		t.Errorf("Could not read extracted zip: %v", err)
		return
	}

	if len(zipReader.File) != 1 {
		t.Errorf("Expected 1 file in zip, got %d", len(zipReader.File))
		return
	}

	if zipReader.File[0].Name != "test.txt" {
		t.Errorf("Expected file name 'test.txt', got '%s'", zipReader.File[0].Name)
	}
}

func TestExtractCompletionScriptsFromZip(t *testing.T) {
	// Create a mock zip file with completion scripts
	var zipBuffer bytes.Buffer
	zipWriter := zip.NewWriter(&zipBuffer)

	// Add bash completion script
	bashFile, err := zipWriter.Create("bazel-complete.bash")
	if err != nil {
		t.Fatalf("Failed to create bash completion file: %v", err)
	}
	bashContent := "# Bash completion for bazel"
	bashFile.Write([]byte(bashContent))

	// Add fish completion script
	fishFile, err := zipWriter.Create("bazel.fish")
	if err != nil {
		t.Fatalf("Failed to create fish completion file: %v", err)
	}
	fishContent := "# Fish completion for bazel"
	fishFile.Write([]byte(fishContent))

	// Add unrelated file
	otherFile, err := zipWriter.Create("bazel")
	if err != nil {
		t.Fatalf("Failed to create other file: %v", err)
	}
	otherFile.Write([]byte("bazel binary"))

	zipWriter.Close()

	scripts, err := extractCompletionScriptsFromZip(zipBuffer.Bytes())
	if err != nil {
		t.Errorf("extractCompletionScriptsFromZip() error: %v", err)
		return
	}

	if len(scripts) != 2 {
		t.Errorf("Expected 2 completion scripts, got %d", len(scripts))
		return
	}

	if scripts["bazel-complete.bash"] != bashContent {
		t.Errorf("Bash completion content mismatch. Got: %q, want: %q", scripts["bazel-complete.bash"], bashContent)
	}

	if scripts["bazel.fish"] != fishContent {
		t.Errorf("Fish completion content mismatch. Got: %q, want: %q", scripts["bazel.fish"], fishContent)
	}
}

func TestExtractCompletionScriptsFromZipMissingBash(t *testing.T) {
	// Create a zip file without bash completion
	var zipBuffer bytes.Buffer
	zipWriter := zip.NewWriter(&zipBuffer)

	// Add only fish completion script
	fishFile, err := zipWriter.Create("bazel.fish")
	if err != nil {
		t.Fatalf("Failed to create fish completion file: %v", err)
	}
	fishFile.Write([]byte("# Fish completion for bazel"))

	zipWriter.Close()

	_, err = extractCompletionScriptsFromZip(zipBuffer.Bytes())
	if err == nil {
		t.Error("extractCompletionScriptsFromZip() expected error for missing bash completion but got none")
	}

	expectedError := "bazel-complete.bash not found in zip file"
	if err.Error() != expectedError {
		t.Errorf("extractCompletionScriptsFromZip() error = %q, want %q", err.Error(), expectedError)
	}
}

func TestExtractCompletionScriptsFromZipMissingFish(t *testing.T) {
	// Create a zip file with only bash completion (fish is optional)
	var zipBuffer bytes.Buffer
	zipWriter := zip.NewWriter(&zipBuffer)

	// Add only bash completion script
	bashFile, err := zipWriter.Create("bazel-complete.bash")
	if err != nil {
		t.Fatalf("Failed to create bash completion file: %v", err)
	}
	bashContent := "# Bash completion for bazel"
	bashFile.Write([]byte(bashContent))

	zipWriter.Close()

	scripts, err := extractCompletionScriptsFromZip(zipBuffer.Bytes())
	if err != nil {
		t.Errorf("extractCompletionScriptsFromZip() unexpected error: %v", err)
		return
	}

	if len(scripts) != 1 {
		t.Errorf("Expected 1 completion script, got %d", len(scripts))
		return
	}

	if scripts["bazel-complete.bash"] != bashContent {
		t.Errorf("Bash completion content mismatch. Got: %q, want: %q", scripts["bazel-complete.bash"], bashContent)
	}

	// Fish completion should not be present
	if _, found := scripts["bazel.fish"]; found {
		t.Error("Fish completion should not be present when not in zip file")
	}
}

func TestHandleCompletionCommandUnsupportedShell(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "TestHandleCompletionCommand")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	installation := &BazelInstallation{
		Version: "8.1.1",
		Path:    "/fake/path/to/bazel",
	}

	args := []string{"completion", "zsh"}
	err = handleCompletionCommand(args, installation, config.Null())

	if err == nil {
		t.Error("handleCompletionCommand() expected error for unsupported shell but got none")
		return
	}

	expectedError := "only bash and fish completion are supported, got: zsh"
	if err.Error() != expectedError {
		t.Errorf("handleCompletionCommand() error = %q, want %q", err.Error(), expectedError)
	}
}

func TestHandleCompletionCommandMissingShell(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "TestHandleCompletionCommand")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	installation := &BazelInstallation{
		Version: "8.1.1",
		Path:    "/fake/path/to/bazel",
	}

	args := []string{"completion"}
	err = handleCompletionCommand(args, installation, config.Null())

	if err == nil {
		t.Error("handleCompletionCommand() expected error for missing shell but got none")
		return
	}

	expectedError := "only bash and fish completion are supported, got: "
	if err.Error() != expectedError {
		t.Errorf("handleCompletionCommand() error = %q, want %q", err.Error(), expectedError)
	}
}

func TestGetBazelCompletionScriptUnsupportedShell(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "TestGetBazelCompletionScript")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	_, err = getBazelCompletionScript("8.1.1", tmpDir, "powershell", config.Null())

	if err == nil {
		t.Error("getBazelCompletionScript() expected error for unsupported shell but got none")
		return
	}

	expectedError := "unsupported shell: powershell"
	if err.Error() != expectedError {
		t.Errorf("getBazelCompletionScript() error = %q, want %q", err.Error(), expectedError)
	}
}

func TestCompletionScriptCaching(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "TestCompletionScriptCaching")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Create mock installer content and compute its hash
	installerContent := []byte(`#!/bin/bash
echo "Mock bazel installer"
# Mock installer content`)

	h := sha256.New()
	h.Write(installerContent)
	installerHash := strings.ToLower(fmt.Sprintf("%x", h.Sum(nil)))

	// Create cache directory structure using installer content hash
	casDir := filepath.Join(tmpDir, "downloads", "sha256")
	completionDir := filepath.Join(casDir, installerHash, "completion")
	err = os.MkdirAll(completionDir, 0755)
	if err != nil {
		t.Fatalf("Failed to create completion dir: %v", err)
	}

	// Create metadata mapping
	installerFile, err := platforms.DetermineBazelInstallerFilename("8.1.1", config.Null())
	if err != nil {
		t.Fatalf("failed to determine installer filename: %v", err)
	}
	metadataDir := filepath.Join(tmpDir, "downloads", "metadata", "bazelbuild")
	err = os.MkdirAll(metadataDir, 0755)
	if err != nil {
		t.Fatalf("Failed to create metadata dir: %v", err)
	}
	mappingPath := filepath.Join(metadataDir, installerFile)
	err = os.WriteFile(mappingPath, []byte(installerHash), 0644)
	if err != nil {
		t.Fatalf("Failed to write mapping file: %v", err)
	}

	// Write cached bash completion script
	bashContent := "# Cached bash completion for bazel"
	bashPath := filepath.Join(completionDir, "bazel-complete.bash")
	err = os.WriteFile(bashPath, []byte(bashContent), 0644)
	if err != nil {
		t.Fatalf("Failed to write cached bash completion: %v", err)
	}

	// Write cached fish completion script
	fishContent := "# Cached fish completion for bazel"
	fishPath := filepath.Join(completionDir, "bazel.fish")
	err = os.WriteFile(fishPath, []byte(fishContent), 0644)
	if err != nil {
		t.Fatalf("Failed to write cached fish completion: %v", err)
	}

	// Test reading cached bash completion
	bashResult, err := getBazelCompletionScript("8.1.1", tmpDir, "bash", config.Null())
	if err != nil {
		t.Errorf("getBazelCompletionScript(bash) error: %v", err)
		return
	}

	if bashResult != bashContent {
		t.Errorf("getBazelCompletionScript(bash) = %q, want %q", bashResult, bashContent)
	}

	// Test reading cached fish completion
	fishResult, err := getBazelCompletionScript("8.1.1", tmpDir, "fish", config.Null())
	if err != nil {
		t.Errorf("getBazelCompletionScript(fish) error: %v", err)
		return
	}

	if fishResult != fishContent {
		t.Errorf("getBazelCompletionScript(fish) = %q, want %q", fishResult, fishContent)
	}
}

func TestExtractCompletionScriptsFromInstallerIntegration(t *testing.T) {
	// Create a complete mock installer with embedded zip containing completion scripts
	scriptContent := `#!/bin/bash
echo "Bazel installer script"
# Script content here
exit 0
`

	// Create a mock zip file with completion scripts
	var zipBuffer bytes.Buffer
	zipWriter := zip.NewWriter(&zipBuffer)

	// Add bash completion script
	bashFile, err := zipWriter.Create("bazel-complete.bash")
	if err != nil {
		t.Fatalf("Failed to create bash completion file: %v", err)
	}
	bashContent := "# Bash completion for bazel\ncomplete -W 'build test run' bazel"
	bashFile.Write([]byte(bashContent))

	// Add fish completion script
	fishFile, err := zipWriter.Create("bazel.fish")
	if err != nil {
		t.Fatalf("Failed to create fish completion file: %v", err)
	}
	fishContent := "# Fish completion for bazel\ncomplete -c bazel -a 'build test run'"
	fishFile.Write([]byte(fishContent))

	// Add bazel binary (mock)
	bazelFile, err := zipWriter.Create("bazel")
	if err != nil {
		t.Fatalf("Failed to create bazel file: %v", err)
	}
	bazelFile.Write([]byte("fake bazel binary"))

	zipWriter.Close()

	// Combine script and zip to create installer
	installerContent := append([]byte(scriptContent), zipBuffer.Bytes()...)

	// Test the complete extraction process
	scripts, err := extractCompletionScriptsFromInstaller(installerContent)
	if err != nil {
		t.Errorf("extractCompletionScriptsFromInstaller() error: %v", err)
		return
	}

	if len(scripts) != 2 {
		t.Errorf("Expected 2 completion scripts, got %d", len(scripts))
		return
	}

	if scripts["bazel-complete.bash"] != bashContent {
		t.Errorf("Bash completion content mismatch")
	}

	if scripts["bazel.fish"] != fishContent {
		t.Errorf("Fish completion content mismatch")
	}
}

func TestPrependDirToPathListWithEqualsInPath(t *testing.T) {
	cmd := &exec.Cmd{
		Env: []string{
			"PATH=/path/with=equals:/another/path",
			"OTHER_VAR=value",
		},
	}

	prependDirToPathList(cmd, "/new/dir")

	// Check that PATH was properly updated
	found := false
	for _, env := range cmd.Env {
		if strings.HasPrefix(env, "PATH=") {
			found = true
			// Should contain the new directory at the beginning
			if !strings.Contains(env, "/new/dir") {
				t.Errorf("Expected PATH to contain '/new/dir', got: %s", env)
			}
			// Should contain the original PATH value
			if !strings.Contains(env, "/path/with=equals:/another/path") {
				t.Errorf("Expected PATH to contain original value, got: %s", env)
			}
			break
		}
	}

	if !found {
		t.Error("PATH environment variable not found")
	}
}

func TestRunBazeliskWithStderrRedirection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Skipping on Windows due to executable format requirements")
	}

	tmpDir, err := os.MkdirTemp("", "TestRunBazeliskWithStderrRedirection")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	bazelDir := filepath.Join(tmpDir, "bazel")
	err = os.MkdirAll(bazelDir, 0755)
	if err != nil {
		t.Fatalf("Failed to create bazel dir: %v", err)
	}

	mockBazelPath := filepath.Join(bazelDir, "bazel")
	scriptContent := "#!/bin/sh\necho 'stdout message'\necho 'stderr message' >&2\nexit 0\n"

	err = os.WriteFile(mockBazelPath, []byte(scriptContent), 0755)
	if err != nil {
		t.Fatalf("Failed to create mock bazel: %v", err)
	}

	var stdoutBuf bytes.Buffer
	var stderrBuf bytes.Buffer

	cfg := config.Static(map[string]string{
		"USE_BAZEL_VERSION": mockBazelPath,
		"BAZELISK_HOME":     tmpDir,
	})

	argsFunc := func(_ string) []string {
		return []string{"version"}
	}

	repos := CreateRepositories(nil, nil, nil, nil, false)

	exitCode, err := RunBazeliskWithArgsFuncAndConfigAndOutAndErr(argsFunc, repos, cfg, &stdoutBuf, &stderrBuf)
	if err != nil {
		t.Fatalf("RunBazeliskWithArgsFuncAndConfigAndOutAndErr failed: %v", err)
	}

	if exitCode != 0 {
		t.Errorf("Expected exit code 0, got %d", exitCode)
	}

	stdoutContent := stdoutBuf.String()
	if !strings.Contains(stdoutContent, "stdout message") {
		t.Errorf("Expected stdout to contain 'stdout message', got: %q", stdoutContent)
	}

	stderrContent := stderrBuf.String()
	if !strings.Contains(stderrContent, "stderr message") {
		t.Errorf("Expected stderr to contain 'stderr message', got: %q", stderrContent)
	}

	if strings.Contains(stdoutContent, "stderr message") {
		t.Error("stderr content should not appear in stdout")
	}

	if strings.Contains(stderrContent, "stdout message") {
		t.Error("stdout content should not appear in stderr")
	}
}

func TestMakeDefaultConfigFromDir(t *testing.T) {
	setIsolatedHome := func(t *testing.T) {
		t.Helper()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("BAZELISK_TEST_KEY", "")
	}

	t.Run("reads workspace bazeliskrc from dir instead of cwd", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".bazeliskrc"), []byte("BAZELISK_TEST_KEY=from-dir\n"), 0600); err != nil {
			t.Fatalf("Failed to write .bazeliskrc: %v", err)
		}
		workingDirectory := t.TempDir()
		if err := os.WriteFile(filepath.Join(workingDirectory, ".bazeliskrc"), []byte("BAZELISK_TEST_KEY=from-cwd\n"), 0600); err != nil {
			t.Fatalf("Failed to write cwd .bazeliskrc: %v", err)
		}
		t.Chdir(workingDirectory)

		cfg, err := MakeDefaultConfigFromDir(dir)
		if err != nil {
			t.Fatalf("MakeDefaultConfigFromDir failed unexpectedly: %v", err)
		}
		if got := cfg.Get("BAZELISK_TEST_KEY"); got != "from-dir" {
			t.Fatalf("MakeDefaultConfigFromDir returned config with BAZELISK_TEST_KEY=%q, want %q", got, "from-dir")
		}
	})

	t.Run("empty dir returns error", func(t *testing.T) {
		setIsolatedHome(t)
		if _, err := MakeDefaultConfigFromDir(""); err == nil {
			t.Fatal("MakeDefaultConfigFromDir(\"\") succeeded, want error")
		}
	})

	t.Run("unreadable user bazeliskrc returns error", func(t *testing.T) {
		setIsolatedHome(t)
		if err := os.Mkdir(filepath.Join(os.Getenv("HOME"), ".bazeliskrc"), 0700); err != nil {
			t.Fatalf("Failed to create user .bazeliskrc directory: %v", err)
		}
		if _, err := MakeDefaultConfigFromDir(t.TempDir()); err == nil {
			t.Fatal("MakeDefaultConfigFromDir succeeded with unreadable user .bazeliskrc, want error")
		}
	})

	t.Run("unreadable workspace bazeliskrc returns error", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("Skipping permission test on Windows or as root")
		}
		setIsolatedHome(t)
		dir := t.TempDir()
		rcPath := filepath.Join(dir, ".bazeliskrc")
		if err := os.WriteFile(rcPath, []byte("BAZELISK_TEST_KEY=from-dir\n"), 0000); err != nil {
			t.Fatalf("Failed to write unreadable .bazeliskrc: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(rcPath, 0600) })
		if _, err := MakeDefaultConfigFromDir(dir); err == nil {
			t.Fatal("MakeDefaultConfigFromDir succeeded with unreadable workspace .bazeliskrc, want error")
		}
	})

	t.Run("relative paths", func(t *testing.T) {
		setIsolatedHome(t)
		root := t.TempDir()
		parent := filepath.Join(root, "parent")
		if err := os.MkdirAll(filepath.Join(parent, "sub"), 0700); err != nil {
			t.Fatalf("Failed to create sub: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, ".bazeliskrc"), []byte("BAZELISK_TEST_KEY=from-ancestor\n"), 0600); err != nil {
			t.Fatalf("Failed to write ancestor .bazeliskrc: %v", err)
		}
		t.Chdir(parent)

		cfg, err := MakeDefaultConfigFromDir("sub")
		if err != nil {
			t.Fatalf("MakeDefaultConfigFromDir(\"sub\") failed unexpectedly: %v", err)
		}
		if got := cfg.Get("BAZELISK_TEST_KEY"); got != "from-ancestor" {
			t.Fatalf("MakeDefaultConfigFromDir(\"sub\") returned BAZELISK_TEST_KEY=%q, want %q", got, "from-ancestor")
		}

		siblingRoot := t.TempDir()
		cwd := filepath.Join(siblingRoot, "cwd")
		other := filepath.Join(siblingRoot, "other")
		if err := os.MkdirAll(cwd, 0700); err != nil {
			t.Fatalf("Failed to create cwd: %v", err)
		}
		if err := os.MkdirAll(other, 0700); err != nil {
			t.Fatalf("Failed to create other: %v", err)
		}
		if err := os.WriteFile(filepath.Join(cwd, ".bazeliskrc"), []byte("BAZELISK_TEST_KEY=from-cwd\n"), 0600); err != nil {
			t.Fatalf("Failed to write cwd .bazeliskrc: %v", err)
		}
		t.Chdir(cwd)

		cfg, err = MakeDefaultConfigFromDir(filepath.Join("..", "other"))
		if err != nil {
			t.Fatalf("MakeDefaultConfigFromDir(\"../other\") failed unexpectedly: %v", err)
		}
		if got := cfg.Get("BAZELISK_TEST_KEY"); got != "" {
			t.Fatalf("MakeDefaultConfigFromDir(\"../other\") returned BAZELISK_TEST_KEY=%q, want empty string", got)
		}
	})
}

func TestGetBazelInstallationFromDir(t *testing.T) {
	tests := []struct {
		name              string
		writeBazelversion bool
	}{
		{name: "bazelversion in dir", writeBazelversion: true},
		{name: "fallback version without bazelversion in dir", writeBazelversion: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workingDirectory := t.TempDir()
			if err := os.WriteFile(filepath.Join(workingDirectory, ".bazelversion"), []byte(writeFakeBazel(t, "working directory")), 0600); err != nil {
				t.Fatalf("Failed to write .bazelversion: %v", err)
			}
			t.Chdir(workingDirectory)

			dir := t.TempDir()
			bazel := writeFakeBazel(t, "dir")
			values := map[string]string{"BAZELISK_HOME": t.TempDir()}
			if tt.writeBazelversion {
				if err := os.WriteFile(filepath.Join(dir, ".bazelversion"), []byte(bazel), 0600); err != nil {
					t.Fatalf("Failed to write .bazelversion: %v", err)
				}
			} else {
				values["USE_BAZEL_FALLBACK_VERSION"] = "silent:" + bazel
			}

			installation, err := GetBazelInstallationFromDir(CreateRepositories(nil, nil, nil, nil, false), config.Static(values), dir)
			if err != nil {
				t.Fatalf("GetBazelInstallationFromDir failed unexpectedly: %v", err)
			}
			got, err := os.ReadFile(installation.Path)
			if err != nil {
				t.Fatalf("Failed to read %s: %v", installation.Path, err)
			}
			if string(got) != "dir" {
				t.Fatalf("GetBazelInstallationFromDir returned the %q Bazel, want %q", got, "dir")
			}
		})
	}

	t.Run("empty dir returns error", func(t *testing.T) {
		values := map[string]string{
			"BAZELISK_HOME":     t.TempDir(),
			"USE_BAZEL_VERSION": writeFakeBazel(t, "env"),
		}
		if _, err := GetBazelInstallationFromDir(CreateRepositories(nil, nil, nil, nil, false), config.Static(values), ""); err == nil {
			t.Fatal("GetBazelInstallationFromDir with empty dir succeeded, want error")
		}
	})

	t.Run("relative subdirectory finds ancestor bazelversion above cwd", func(t *testing.T) {
		root := t.TempDir()
		parent := filepath.Join(root, "parent")
		if err := os.MkdirAll(filepath.Join(parent, "sub"), 0700); err != nil {
			t.Fatalf("Failed to create directories: %v", err)
		}
		ancestorBazel := writeFakeBazel(t, "ancestor")
		if err := os.WriteFile(filepath.Join(root, ".bazelversion"), []byte(ancestorBazel), 0600); err != nil {
			t.Fatalf("Failed to write .bazelversion: %v", err)
		}
		t.Chdir(parent)

		values := map[string]string{
			"BAZELISK_HOME":              t.TempDir(),
			"USE_BAZEL_FALLBACK_VERSION": "silent:" + writeFakeBazel(t, "fallback"),
		}
		installation, err := GetBazelInstallationFromDir(CreateRepositories(nil, nil, nil, nil, false), config.Static(values), "sub")
		if err != nil {
			t.Fatalf("GetBazelInstallationFromDir failed unexpectedly: %v", err)
		}
		got, err := os.ReadFile(installation.Path)
		if err != nil {
			t.Fatalf("Failed to read %s: %v", installation.Path, err)
		}
		if string(got) != "ancestor" {
			t.Fatalf("GetBazelInstallationFromDir returned the %q Bazel, want %q", got, "ancestor")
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
		if err := os.WriteFile(filepath.Join(cwd, ".bazelversion"), []byte(writeFakeBazel(t, "cwd")), 0600); err != nil {
			t.Fatalf("Failed to write .bazelversion: %v", err)
		}
		t.Chdir(cwd)

		values := map[string]string{
			"BAZELISK_HOME":              t.TempDir(),
			"USE_BAZEL_FALLBACK_VERSION": "silent:" + writeFakeBazel(t, "fallback"),
		}
		installation, err := GetBazelInstallationFromDir(CreateRepositories(nil, nil, nil, nil, false), config.Static(values), filepath.Join("..", "other"))
		if err != nil {
			t.Fatalf("GetBazelInstallationFromDir failed unexpectedly: %v", err)
		}
		got, err := os.ReadFile(installation.Path)
		if err != nil {
			t.Fatalf("Failed to read %s: %v", installation.Path, err)
		}
		if string(got) != "fallback" {
			t.Fatalf("GetBazelInstallationFromDir returned the %q Bazel, want %q", got, "fallback")
		}
	})
}

func TestMakeBazelCmdFromDir(t *testing.T) {
	assertCmdDirAndPWD := func(t *testing.T, cmd *exec.Cmd, wantDir string) {
		t.Helper()
		if cmd.Dir != wantDir {
			t.Fatalf("MakeBazelCmdFromDir returned cmd.Dir=%q, want %q", cmd.Dir, wantDir)
		}
		if runtime.GOOS == "windows" {
			return
		}
		var pwdValues []string
		for _, entry := range cmd.Env {
			if value, ok := strings.CutPrefix(entry, "PWD="); ok {
				pwdValues = append(pwdValues, value)
			}
		}
		if len(pwdValues) != 1 || pwdValues[0] != wantDir {
			t.Fatalf("MakeBazelCmdFromDir returned PWD=%v in cmd.Env, want [%q]", pwdValues, wantDir)
		}
	}

	writeWorkspaceWrapper := func(t *testing.T, workspaceDir string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(workspaceDir, "WORKSPACE"), nil, 0600); err != nil {
			t.Fatalf("Failed to write WORKSPACE: %v", err)
		}
		wrapper := filepath.Join(workspaceDir, "tools", "bazel")
		if err := os.MkdirAll(filepath.Dir(wrapper), 0700); err != nil {
			t.Fatalf("Failed to create tools directory: %v", err)
		}
		if err := os.WriteFile(wrapper, nil, 0700); err != nil {
			t.Fatalf("Failed to write wrapper: %v", err)
		}
		return wrapper
	}

	t.Run("delegates to wrapper in dir and sets cmd.Dir and PWD", func(t *testing.T) {
		// Wrappers without a .ps1 or .bat extension can't be run on Windows.
		if runtime.GOOS == "windows" {
			t.Skip("Skipping on Windows")
		}

		dir := t.TempDir()
		wrapper := writeWorkspaceWrapper(t, dir)
		t.Chdir(t.TempDir())

		cmd, err := MakeBazelCmdFromDir("bazel_real", dir, []string{"version"}, nil, nil, config.Null())
		if err != nil {
			t.Fatalf("MakeBazelCmdFromDir failed unexpectedly: %v", err)
		}
		if cmd.Path != wrapper {
			t.Fatalf("MakeBazelCmdFromDir returned a command running %q, want %q", cmd.Path, wrapper)
		}
		if !slices.Contains(cmd.Env, "BAZEL_REAL=bazel_real") {
			t.Fatalf("MakeBazelCmdFromDir returned a command without BAZEL_REAL=bazel_real in its environment: %v", cmd.Env)
		}
		assertCmdDirAndPWD(t, cmd, dir)
	})

	t.Run("outside workspace ignores wrapper in cwd", func(t *testing.T) {
		cwd := t.TempDir()
		writeWorkspaceWrapper(t, cwd)
		t.Chdir(cwd)

		dir := t.TempDir()
		cmd, err := MakeBazelCmdFromDir("bazel_real", dir, []string{"version"}, nil, nil, config.Null())
		if err != nil {
			t.Fatalf("MakeBazelCmdFromDir failed unexpectedly: %v", err)
		}
		if cmd.Path != "bazel_real" {
			t.Fatalf("MakeBazelCmdFromDir returned a command running %q, want %q", cmd.Path, "bazel_real")
		}
		if slices.Contains(cmd.Env, "BAZEL_REAL=bazel_real") {
			t.Fatalf("MakeBazelCmdFromDir unexpectedly set BAZEL_REAL=bazel_real in cmd.Env")
		}
		assertCmdDirAndPWD(t, cmd, dir)
	})

	t.Run("empty dir returns error", func(t *testing.T) {
		if _, err := MakeBazelCmdFromDir("bazel_real", "", []string{"version"}, nil, nil, config.Null()); err == nil {
			t.Fatal("MakeBazelCmdFromDir with empty dir succeeded, want error")
		}
	})

	t.Run("relative subdirectory finds wrapper in ancestor workspace above cwd", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Skipping on Windows")
		}

		root := t.TempDir()
		wrapper := writeWorkspaceWrapper(t, root)
		parent := filepath.Join(root, "parent")
		sub := filepath.Join(parent, "sub")
		if err := os.MkdirAll(sub, 0700); err != nil {
			t.Fatalf("Failed to create sub: %v", err)
		}
		t.Chdir(parent)

		cmd, err := MakeBazelCmdFromDir("bazel_real", "sub", []string{"version"}, nil, nil, config.Null())
		if err != nil {
			t.Fatalf("MakeBazelCmdFromDir failed unexpectedly: %v", err)
		}
		if cmd.Path != wrapper {
			t.Fatalf("MakeBazelCmdFromDir returned a command running %q, want %q", cmd.Path, wrapper)
		}
		assertCmdDirAndPWD(t, cmd, sub)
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
		writeWorkspaceWrapper(t, cwd)
		t.Chdir(cwd)

		cmd, err := MakeBazelCmdFromDir("bazel_real", filepath.Join("..", "other"), []string{"version"}, nil, nil, config.Null())
		if err != nil {
			t.Fatalf("MakeBazelCmdFromDir failed unexpectedly: %v", err)
		}
		if cmd.Path != "bazel_real" {
			t.Fatalf("MakeBazelCmdFromDir returned a command running %q, want %q", cmd.Path, "bazel_real")
		}
		assertCmdDirAndPWD(t, cmd, other)
	})
}

func writeFakeBazel(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bazel"+platforms.DetermineExecutableFilenameSuffix())
	if err := os.WriteFile(path, []byte(content), 0700); err != nil {
		t.Fatalf("Failed to write fake Bazel: %v", err)
	}
	return path
}
