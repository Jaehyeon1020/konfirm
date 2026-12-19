package config

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"konfirm/internal/constants"
	"konfirm/internal/store"
)

func TestGetBuiltinPresets(t *testing.T) {
	presets := constants.GetBuiltinPresets()
	readonly, ok := presets["readonly"]
	if !ok {
		t.Fatal("builtin preset 'readonly' not found")
	}
	if len(readonly) == 0 {
		t.Fatal("builtin preset 'readonly' has no subcommands")
	}

	validSubcommands := make(map[string]bool)
	for _, sub := range constants.GetKubectlSubcommands() {
		validSubcommands[sub] = true
	}
	for _, sub := range readonly {
		if !validSubcommands[sub] {
			t.Fatalf("builtin preset 'readonly' contains invalid subcommand: %q", sub)
		}
	}
}

func TestMergePresetsUserOverridesBuiltin(t *testing.T) {
	builtin := map[string][]string{"readonly": {"get"}}
	user := map[string][]string{"readonly": {"logs"}, "custom": {"apply"}}

	merged := mergePresets(builtin, user)

	if got := merged["readonly"]; len(got) != 1 || got[0] != "logs" {
		t.Fatalf("merged[readonly] = %v, want [logs] (user overrides builtin)", got)
	}
	if got := merged["custom"]; len(got) != 1 || got[0] != "apply" {
		t.Fatalf("merged[custom] = %v, want [apply]", got)
	}
}

func TestHandlePresetApplyIncludesBuiltinWithoutUserPresets(t *testing.T) {
	cfg := store.Config{}

	var capturedInput string
	var savedCfg store.Config
	var stdout bytes.Buffer
	restore := stubDeps(t, deps{
		stdout: &stdout,
		runFzf: func(args []string, input string) (string, error) {
			capturedInput = input
			return "readonly", nil
		},
		saveConfig: func(c store.Config) error {
			savedCfg = c
			return nil
		},
	})
	defer restore()

	code := handlePresetApply(cfg, "prod-cluster")
	if code != 0 {
		t.Fatalf("handlePresetApply() code = %d, want 0", code)
	}
	if !strings.Contains(capturedInput, "readonly") {
		t.Fatalf("apply preset list missing builtin 'readonly'\ninput:\n%s", capturedInput)
	}

	allowed := savedCfg.PermanentAllowKubectlSubcmds["prod-cluster"]
	if len(allowed) == 0 {
		t.Fatalf("allowed subcommands empty after applying builtin preset")
	}
}

func TestHandlePresetDeleteExcludesBuiltin(t *testing.T) {
	cfg := store.Config{}

	restore := stubDeps(t, deps{})
	defer restore()

	code := handlePresetDelete(cfg)
	if code != 1 {
		t.Fatalf("handlePresetDelete() with no user presets code = %d, want 1", code)
	}
}

func TestMergeUnique(t *testing.T) {
	tests := []struct {
		name      string
		existing  []string
		additions []string
		want      []string
	}{
		{"no overlap", []string{"get"}, []string{"logs", "describe"}, []string{"get", "logs", "describe"}},
		{"full overlap", []string{"get", "logs"}, []string{"get", "logs"}, []string{"get", "logs"}},
		{"partial overlap", []string{"get"}, []string{"get", "logs"}, []string{"get", "logs"}},
		{"empty existing", nil, []string{"get"}, []string{"get"}},
		{"empty additions", []string{"get"}, nil, []string{"get"}},
		{"both empty", nil, nil, []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeUnique(tt.existing, tt.additions)
			if len(got) != len(tt.want) {
				t.Fatalf("mergeUnique(%v, %v) = %v, want %v", tt.existing, tt.additions, got, tt.want)
			}
			for i, item := range got {
				if item != tt.want[i] {
					t.Fatalf("mergeUnique(%v, %v) = %v, want %v", tt.existing, tt.additions, got, tt.want)
				}
			}
		})
	}
}

func TestPromptForModeIncludesPresetOption(t *testing.T) {
	var capturedInput string
	restore := stubDeps(t, deps{
		runFzf: func(args []string, input string) (string, error) {
			capturedInput = input
			return "Manage presets", nil
		},
	})
	defer restore()

	mode, err := promptForMode()
	if err != nil {
		t.Fatalf("promptForMode() error = %v, want nil", err)
	}
	if mode != "preset" {
		t.Fatalf("promptForMode() mode = %q, want %q", mode, "preset")
	}
	if !strings.Contains(capturedInput, "Manage presets") {
		t.Fatalf("promptForMode() fzf input missing %q\ninput:\n%s", "Manage presets", capturedInput)
	}
}

func TestPromptForModeAdd(t *testing.T) {
	restore := stubDeps(t, deps{
		runFzf: func(args []string, input string) (string, error) {
			return "Add subcommands to allowlist", nil
		},
	})
	defer restore()

	mode, err := promptForMode()
	if err != nil {
		t.Fatalf("promptForMode() error = %v, want nil", err)
	}
	if mode != "add" {
		t.Fatalf("promptForMode() mode = %q, want %q", mode, "add")
	}
}

func TestPromptForModeRemove(t *testing.T) {
	restore := stubDeps(t, deps{
		runFzf: func(args []string, input string) (string, error) {
			return "Remove subcommands from allowlist", nil
		},
	})
	defer restore()

	mode, err := promptForMode()
	if err != nil {
		t.Fatalf("promptForMode() error = %v, want nil", err)
	}
	if mode != "remove" {
		t.Fatalf("promptForMode() mode = %q, want %q", mode, "remove")
	}
}

func TestPromptForPresetAction(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{"create", "Create a preset", "create", false},
		{"apply", "Apply a preset to allowlist", "apply", false},
		{"delete", "Delete a preset", "delete", false},
		{"unknown", "something else", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			restore := stubDeps(t, deps{
				runFzf: func(args []string, input string) (string, error) {
					return tt.input, nil
				},
			})
			defer restore()

			got, err := promptForPresetAction()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("promptForPresetAction() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("promptForPresetAction() error = %v, want nil", err)
			}
			if got != tt.want {
				t.Fatalf("promptForPresetAction() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSelectPresetReturnsSortedNames(t *testing.T) {
	var capturedInput string
	restore := stubDeps(t, deps{
		runFzf: func(args []string, input string) (string, error) {
			capturedInput = input
			return "alpha", nil
		},
	})
	defer restore()

	presets := map[string][]string{
		"zeta":  {"get"},
		"alpha": {"logs"},
		"mid":   {"describe"},
	}

	name, err := selectPreset(presets, "apply")
	if err != nil {
		t.Fatalf("selectPreset() error = %v, want nil", err)
	}
	if name != "alpha" {
		t.Fatalf("selectPreset() = %q, want %q", name, "alpha")
	}

	lines := strings.Split(capturedInput, "\n")
	if len(lines) != 3 {
		t.Fatalf("selectPreset() fzf input lines = %d, want 3", len(lines))
	}
	if lines[0] != "alpha" || lines[1] != "mid" || lines[2] != "zeta" {
		t.Fatalf("selectPreset() fzf input not sorted: %v", lines)
	}
}

func TestSelectPresetEmptyPresets(t *testing.T) {
	restore := stubDeps(t, deps{})
	defer restore()

	_, err := selectPreset(map[string][]string{}, "apply")
	if err == nil {
		t.Fatalf("selectPreset() error = nil, want error for empty presets")
	}
	if !strings.Contains(err.Error(), "no presets defined") {
		t.Fatalf("selectPreset() error = %v, want containing 'no presets defined'", err)
	}
}

func TestHandlePresetApply(t *testing.T) {
	cfg := store.Config{
		PermanentAllowKubectlSubcmds: map[string][]string{
			"prod-cluster": {"get"},
		},
		Presets: map[string][]string{
			"readonly": {"get", "logs", "describe"},
		},
	}

	var savedCfg store.Config
	var stdout bytes.Buffer
	restore := stubDeps(t, deps{
		stdout: &stdout,
		runFzf: func(args []string, input string) (string, error) {
			return "readonly", nil
		},
		saveConfig: func(c store.Config) error {
			savedCfg = c
			return nil
		},
	})
	defer restore()

	code := handlePresetApply(cfg, "prod-cluster")
	if code != 0 {
		t.Fatalf("handlePresetApply() code = %d, want 0", code)
	}

	allowed := savedCfg.PermanentAllowKubectlSubcmds["prod-cluster"]
	want := []string{"get", "logs", "describe"}
	if len(allowed) != len(want) {
		t.Fatalf("allowed = %v, want %v", allowed, want)
	}
	for i, sub := range allowed {
		if sub != want[i] {
			t.Fatalf("allowed[%d] = %q, want %q", i, sub, want[i])
		}
	}

	if !strings.Contains(stdout.String(), "Applied preset") {
		t.Fatalf("stdout missing 'Applied preset'\nstdout:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "readonly") {
		t.Fatalf("stdout missing preset name\nstdout:\n%s", stdout.String())
	}
}

func TestHandlePresetApplyNoDuplicates(t *testing.T) {
	cfg := store.Config{
		PermanentAllowKubectlSubcmds: map[string][]string{
			"prod-cluster": {"get", "logs"},
		},
		Presets: map[string][]string{
			"readonly": {"get", "logs", "describe"},
		},
	}

	var savedCfg store.Config
	restore := stubDeps(t, deps{
		stdout: bytes.NewBuffer(nil),
		runFzf: func(args []string, input string) (string, error) {
			return "readonly", nil
		},
		saveConfig: func(c store.Config) error {
			savedCfg = c
			return nil
		},
	})
	defer restore()

	code := handlePresetApply(cfg, "prod-cluster")
	if code != 0 {
		t.Fatalf("handlePresetApply() code = %d, want 0", code)
	}

	allowed := savedCfg.PermanentAllowKubectlSubcmds["prod-cluster"]
	if len(allowed) != 3 {
		t.Fatalf("allowed = %v (len %d), want 3 items without duplicates", allowed, len(allowed))
	}
}

func TestHandlePresetDelete(t *testing.T) {
	cfg := store.Config{
		Presets: map[string][]string{
			"readonly": {"get", "logs"},
			"devops":   {"apply", "delete"},
		},
	}

	var savedCfg store.Config
	var stdout bytes.Buffer
	restore := stubDeps(t, deps{
		stdout: &stdout,
		runFzf: func(args []string, input string) (string, error) {
			return "devops", nil
		},
		saveConfig: func(c store.Config) error {
			savedCfg = c
			return nil
		},
	})
	defer restore()

	code := handlePresetDelete(cfg)
	if code != 0 {
		t.Fatalf("handlePresetDelete() code = %d, want 0", code)
	}

	if _, ok := savedCfg.Presets["devops"]; ok {
		t.Fatalf("preset 'devops' still exists after delete")
	}
	if _, ok := savedCfg.Presets["readonly"]; !ok {
		t.Fatalf("preset 'readonly' should still exist")
	}
	if !strings.Contains(stdout.String(), "deleted") {
		t.Fatalf("stdout missing 'deleted'\nstdout:\n%s", stdout.String())
	}
}

func TestHandlePresetCreate(t *testing.T) {
	var savedCfg store.Config
	var stdout bytes.Buffer

	restore := stubDeps(t, deps{
		stdout: &stdout,
		readLine: func(prompt string) (string, error) {
			return "mypreset", nil
		},
		runFzf: func(args []string, input string) (string, error) {
			return "get\nlogs\n", nil
		},
		saveConfig: func(c store.Config) error {
			savedCfg = c
			return nil
		},
	})
	defer restore()

	cfg := store.Config{}
	code := handlePresetCreate(cfg)
	if code != 0 {
		t.Fatalf("handlePresetCreate() code = %d, want 0", code)
	}

	preset, ok := savedCfg.Presets["mypreset"]
	if !ok {
		t.Fatalf("preset 'mypreset' not found in saved config")
	}
	if len(preset) != 2 || preset[0] != "get" || preset[1] != "logs" {
		t.Fatalf("preset = %v, want [get logs]", preset)
	}
	if !strings.Contains(stdout.String(), "mypreset") {
		t.Fatalf("stdout missing preset name\nstdout:\n%s", stdout.String())
	}
}

func TestHandlePresetCreateEmptyName(t *testing.T) {
	restore := stubDeps(t, deps{
		readLine: func(prompt string) (string, error) {
			return "", nil
		},
	})
	defer restore()

	code := handlePresetCreate(store.Config{})
	if code != 1 {
		t.Fatalf("handlePresetCreate() with empty name code = %d, want 1", code)
	}
}

func TestRunPresetFlowDispatchesToApply(t *testing.T) {
	cfg := store.Config{
		Presets: map[string][]string{
			"readonly": {"get"},
		},
	}

	var savedCfg store.Config
	var stdout bytes.Buffer
	restore := stubDeps(t, deps{
		stdout: &stdout,
		runFzf: func(args []string, input string) (string, error) {
			for _, arg := range args {
				if arg == "Preset action > " {
					return "Apply a preset to allowlist", nil
				}
				if arg == "Select a preset to apply > " {
					return "readonly", nil
				}
			}
			return "", errors.New("unexpected fzf call")
		},
		saveConfig: func(c store.Config) error {
			savedCfg = c
			return nil
		},
	})
	defer restore()

	code := runPresetFlow(cfg, "prod-cluster")
	if code != 0 {
		t.Fatalf("runPresetFlow() code = %d, want 0", code)
	}

	allowed := savedCfg.PermanentAllowKubectlSubcmds["prod-cluster"]
	if len(allowed) != 1 || allowed[0] != "get" {
		t.Fatalf("allowed = %v, want [get]", allowed)
	}
}

func TestRunPresetFlowCancelled(t *testing.T) {
	restore := stubDeps(t, deps{
		runFzf: func(args []string, input string) (string, error) {
			return "", ErrUserCancelled
		},
	})
	defer restore()

	code := runPresetFlow(store.Config{}, "prod-cluster")
	if code != 130 {
		t.Fatalf("runPresetFlow() cancelled code = %d, want 130", code)
	}
}

func TestRunDispatchesToPresetFlow(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	savedCfg := store.Config{}

	restore := stubDeps(t, deps{
		stdout: &stdout,
		stderr: &stderr,
		runFzf: func(args []string, input string) (string, error) {
			if strings.Contains(input, "Manage presets") {
				return "Manage presets", nil
			}
			if strings.Contains(input, "Create a preset") {
				return "Apply a preset to allowlist", nil
			}
			return "readonly", nil
		},
		loadConfig: func() (store.Config, error) {
			return store.Config{
				Presets: map[string][]string{
					"readonly": {"get", "logs"},
				},
			}, nil
		},
		saveConfig: func(c store.Config) error {
			savedCfg = c
			return nil
		},
		currentContext: func() (string, error) { return "prod-cluster", nil },
	})
	defer restore()

	code := Run(nil)
	if code != 0 {
		t.Fatalf("Run(nil) code = %d, want 0", code)
	}

	allowed := savedCfg.PermanentAllowKubectlSubcmds["prod-cluster"]
	if len(allowed) != 2 {
		t.Fatalf("allowed = %v, want [get logs]", allowed)
	}
}

func stubDeps(t *testing.T, replacement deps) func() {
	t.Helper()

	original := commandDeps
	if replacement.stdout == nil {
		replacement.stdout = bytes.NewBuffer(nil)
	}
	if replacement.stderr == nil {
		replacement.stderr = bytes.NewBuffer(nil)
	}
	if replacement.currentContext == nil {
		replacement.currentContext = func() (string, error) { return "dev-cluster", nil }
	}
	if replacement.loadConfig == nil {
		replacement.loadConfig = func() (store.Config, error) { return store.Config{}, nil }
	}
	if replacement.saveConfig == nil {
		replacement.saveConfig = func(c store.Config) error { return nil }
	}
	if replacement.lookPath == nil {
		replacement.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	}
	if replacement.openTTY == nil {
		replacement.openTTY = func() (io.ReadWriteCloser, error) {
			return nil, errors.New("no tty in test")
		}
	}
	if replacement.runFzf == nil {
		replacement.runFzf = func(args []string, input string) (string, error) {
			return "", nil
		}
	}
	if replacement.readLine == nil {
		replacement.readLine = func(prompt string) (string, error) {
			return "", nil
		}
	}

	commandDeps = replacement
	return func() { commandDeps = original }
}
