package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"

	"konfirm/internal/constants"
	"konfirm/internal/context"
	"konfirm/internal/store"
)

var ErrUserCancelled = errors.New("user cancelled")

type deps struct {
	stdout         io.Writer
	stderr         io.Writer
	currentContext func() (string, error)
	loadConfig     func() (store.Config, error)
	saveConfig     func(store.Config) error
	lookPath       func(string) (string, error)
	openTTY        func() (io.ReadWriteCloser, error)
	runFzf         func(args []string, input string) (string, error)
	readLine       func(prompt string) (string, error)
}

var commandDeps = deps{
	stdout:         os.Stdout,
	stderr:         os.Stderr,
	currentContext: context.GetCurrentContext,
	loadConfig:     store.LoadConfig,
	saveConfig:     store.SaveConfig,
	lookPath:       exec.LookPath,
	openTTY:        openTTY,
	runFzf:         runFzfCommand,
	readLine:       readLineFromTTY,
}

func openTTY() (io.ReadWriteCloser, error) {
	return os.OpenFile("/dev/tty", os.O_RDWR, 0)
}

func runFzfCommand(args []string, input string) (string, error) {
	cmd := exec.Command("fzf", args...)
	cmd.Stdin = strings.NewReader(input)

	tty, err := openTTY()
	if err != nil {
		return "", errors.New("no TTY available for fzf")
	}
	defer tty.Close()
	cmd.Stderr = tty

	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 130 {
			return "", ErrUserCancelled
		}
		return "", fmt.Errorf("fzf failed: %w", err)
	}
	return string(output), nil
}

func readLineFromTTY(prompt string) (string, error) {
	tty, err := openTTY()
	if err != nil {
		return "", errors.New("no TTY available for input")
	}
	defer tty.Close()

	fmt.Fprint(tty, prompt)
	reader := bufio.NewReader(tty)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func Run(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(commandDeps.stderr, "usage: konfirm config")
		return 2
	}

	if err := checkDependencies(); err != nil {
		fmt.Fprintln(commandDeps.stderr, err.Error())
		return 1
	}

	currentCtx, err := commandDeps.currentContext()
	if err != nil {
		fmt.Fprintf(commandDeps.stderr, "failed to get current context: %v\n", err)
		return 1
	}

	cfg, err := commandDeps.loadConfig()
	if err != nil {
		fmt.Fprintf(commandDeps.stderr, "failed to load config: %v\n", err)
		return 1
	}

	allSubcommands := constants.GetKubectlSubcommands()

	allowedSubcommands := cfg.PermanentAllowKubectlSubcmds[currentCtx]
	if allowedSubcommands == nil {
		allowedSubcommands = []string{}
	}

	mode, err := promptForMode()
	if err != nil {
		if errors.Is(err, ErrUserCancelled) {
			fmt.Fprintln(commandDeps.stderr, "Cancelled")
			return 130
		}
		fmt.Fprintf(commandDeps.stderr, "mode selection error: %v\n", err)
		return 1
	}

	if mode == "preset" {
		return runPresetFlow(cfg, currentCtx)
	}

	var selectedSubcommands []string
	if mode == "add" {
		selectedSubcommands, err = selectForAdd(allSubcommands, allowedSubcommands, currentCtx)
	} else {
		selectedSubcommands, err = selectForRemove(allowedSubcommands, currentCtx)
	}

	if err != nil {
		if errors.Is(err, ErrUserCancelled) {
			fmt.Fprintln(commandDeps.stderr, "Cancelled")
			return 130
		}
		fmt.Fprintf(commandDeps.stderr, "fzf error: %v\n", err)
		return 1
	}

	if cfg.PermanentAllowKubectlSubcmds == nil {
		cfg.PermanentAllowKubectlSubcmds = make(map[string][]string)
	}

	if mode == "add" {
		allowedSubcommands = append(allowedSubcommands, selectedSubcommands...)
		cfg.PermanentAllowKubectlSubcmds[currentCtx] = allowedSubcommands
	} else {
		cfg.PermanentAllowKubectlSubcmds[currentCtx] = removeFromList(allowedSubcommands, selectedSubcommands)
	}

	if err := commandDeps.saveConfig(cfg); err != nil {
		fmt.Fprintf(commandDeps.stderr, "failed to save config: %v\n", err)
		return 1
	}

	finalList := cfg.PermanentAllowKubectlSubcmds[currentCtx]
	if mode == "add" {
		fmt.Fprintln(commandDeps.stdout, "==================")
		fmt.Fprintf(commandDeps.stdout, "Added %d subcommand(s) for context %s%s%s\n",
			len(selectedSubcommands), constants.ANSI_BOLD_RED, currentCtx, constants.ANSI_RESET)
	} else {
		fmt.Fprintln(commandDeps.stdout, "==================")
		fmt.Fprintf(commandDeps.stdout, "Removed %d subcommand(s) from context %s%s%s\n",
			len(selectedSubcommands), constants.ANSI_BOLD_RED, currentCtx, constants.ANSI_RESET)
	}

	fmt.Fprintln(commandDeps.stdout, "\nCurrent allowed kubectl subcommands:")
	if len(finalList) == 0 {
		fmt.Fprintln(commandDeps.stdout, "  (none)")
	} else {
		for _, sub := range finalList {
			fmt.Fprintf(commandDeps.stdout, "  • %s\n", sub)
		}
	}

	return 0
}

func runPresetFlow(cfg store.Config, ctx string) int {
	action, err := promptForPresetAction()
	if err != nil {
		if errors.Is(err, ErrUserCancelled) {
			fmt.Fprintln(commandDeps.stderr, "Cancelled")
			return 130
		}
		fmt.Fprintf(commandDeps.stderr, "preset action error: %v\n", err)
		return 1
	}

	switch action {
	case "create":
		return handlePresetCreate(cfg)
	case "apply":
		return handlePresetApply(cfg, ctx)
	case "delete":
		return handlePresetDelete(cfg)
	}

	return 0
}

func handlePresetCreate(cfg store.Config) int {
	name, err := commandDeps.readLine("Enter preset name: ")
	if err != nil {
		fmt.Fprintf(commandDeps.stderr, "failed to read preset name: %v\n", err)
		return 1
	}
	if name == "" {
		fmt.Fprintln(commandDeps.stderr, "preset name cannot be empty")
		return 1
	}

	allSubcommands := constants.GetKubectlSubcommands()
	selected, err := selectWithFzf(allSubcommands, name, "create")
	if err != nil {
		if errors.Is(err, ErrUserCancelled) {
			fmt.Fprintln(commandDeps.stderr, "Cancelled")
			return 130
		}
		fmt.Fprintf(commandDeps.stderr, "fzf error: %v\n", err)
		return 1
	}
	if len(selected) == 0 {
		fmt.Fprintln(commandDeps.stderr, "no subcommands selected")
		return 1
	}

	if cfg.Presets == nil {
		cfg.Presets = make(map[string][]string)
	}
	cfg.Presets[name] = selected

	if err := commandDeps.saveConfig(cfg); err != nil {
		fmt.Fprintf(commandDeps.stderr, "failed to save config: %v\n", err)
		return 1
	}

	fmt.Fprintf(commandDeps.stdout, "==================\n")
	fmt.Fprintf(commandDeps.stdout, "Preset %s%s%s saved with %d subcommand(s)\n",
		constants.ANSI_BOLD_BLUE, name, constants.ANSI_RESET, len(selected))
	for _, sub := range selected {
		fmt.Fprintf(commandDeps.stdout, "  • %s\n", sub)
	}
	return 0
}

func handlePresetApply(cfg store.Config, ctx string) int {
	allPresets := mergePresets(constants.GetBuiltinPresets(), cfg.Presets)
	name, err := selectPreset(allPresets, "apply")
	if err != nil {
		if errors.Is(err, ErrUserCancelled) {
			fmt.Fprintln(commandDeps.stderr, "Cancelled")
			return 130
		}
		fmt.Fprintf(commandDeps.stderr, "preset selection error: %v\n", err)
		return 1
	}

	presetSubcommands := allPresets[name]
	if cfg.PermanentAllowKubectlSubcmds == nil {
		cfg.PermanentAllowKubectlSubcmds = make(map[string][]string)
	}

	existing := cfg.PermanentAllowKubectlSubcmds[ctx]
	cfg.PermanentAllowKubectlSubcmds[ctx] = mergeUnique(existing, presetSubcommands)

	if err := commandDeps.saveConfig(cfg); err != nil {
		fmt.Fprintf(commandDeps.stderr, "failed to save config: %v\n", err)
		return 1
	}

	finalList := cfg.PermanentAllowKubectlSubcmds[ctx]
	fmt.Fprintf(commandDeps.stdout, "==================\n")
	fmt.Fprintf(commandDeps.stdout, "Applied preset %s%s%s to context %s%s%s\n",
		constants.ANSI_BOLD_BLUE, name, constants.ANSI_RESET, constants.ANSI_BOLD_RED, ctx, constants.ANSI_RESET)
	fmt.Fprintln(commandDeps.stdout, "\nCurrent allowed kubectl subcommands:")
	if len(finalList) == 0 {
		fmt.Fprintln(commandDeps.stdout, "  (none)")
	} else {
		for _, sub := range finalList {
			fmt.Fprintf(commandDeps.stdout, "  • %s\n", sub)
		}
	}
	return 0
}

func mergePresets(builtin, user map[string][]string) map[string][]string {
	result := make(map[string][]string)
	for name, subs := range builtin {
		result[name] = subs
	}
	for name, subs := range user {
		result[name] = subs
	}
	return result
}

func handlePresetDelete(cfg store.Config) int {
	name, err := selectPreset(cfg.Presets, "delete")
	if err != nil {
		if errors.Is(err, ErrUserCancelled) {
			fmt.Fprintln(commandDeps.stderr, "Cancelled")
			return 130
		}
		fmt.Fprintf(commandDeps.stderr, "preset selection error: %v\n", err)
		return 1
	}

	delete(cfg.Presets, name)

	if err := commandDeps.saveConfig(cfg); err != nil {
		fmt.Fprintf(commandDeps.stderr, "failed to save config: %v\n", err)
		return 1
	}

	fmt.Fprintf(commandDeps.stdout, "==================\n")
	fmt.Fprintf(commandDeps.stdout, "Preset %s%s%s deleted\n",
		constants.ANSI_BOLD_BLUE, name, constants.ANSI_RESET)
	return 0
}

func checkDependencies() error {
	if _, err := commandDeps.lookPath("kubectl"); err != nil {
		return errors.New("kubectl not found in PATH")
	}

	if _, err := commandDeps.lookPath("fzf"); err != nil {
		return fmt.Errorf(`fzf is not installed. To use 'konfirm config', please install fzf:
  https://github.com/junegunn/fzf

Alternatively, you can manage allowed subcommands using:
  konfirm add <subcommand>    # Allow a specific subcommand
  konfirm remove <subcommand> # Remove a specific subcommand
  konfirm status              # Show current configuration`)
	}

	return nil
}

func promptForMode() (string, error) {
	options := []string{
		"Add subcommands to allowlist",
		"Remove subcommands from allowlist",
		"Manage presets",
	}
	input := strings.Join(options, "\n")

	output, err := commandDeps.runFzf(
		[]string{"--ansi", "--prompt", "What would you like to do? > ", "--no-info", "--reverse"},
		input,
	)
	if err != nil {
		return "", err
	}

	selected := strings.TrimSpace(output)
	if strings.Contains(selected, "preset") {
		return "preset", nil
	} else if strings.Contains(selected, "Add") {
		return "add", nil
	} else if strings.Contains(selected, "Remove") {
		return "remove", nil
	}

	return "", ErrUserCancelled
}

func promptForPresetAction() (string, error) {
	options := []string{
		"Create a preset",
		"Apply a preset to allowlist",
		"Delete a preset",
	}
	input := strings.Join(options, "\n")

	output, err := commandDeps.runFzf(
		[]string{"--ansi", "--prompt", "Preset action > ", "--no-info", "--reverse"},
		input,
	)
	if err != nil {
		return "", err
	}

	selected := strings.TrimSpace(output)
	if strings.Contains(selected, "Create") {
		return "create", nil
	} else if strings.Contains(selected, "Apply") {
		return "apply", nil
	} else if strings.Contains(selected, "Delete") {
		return "delete", nil
	}

	return "", ErrUserCancelled
}

func selectPreset(presets map[string][]string, action string) (string, error) {
	if len(presets) == 0 {
		return "", errors.New("no presets defined")
	}

	names := make([]string, 0, len(presets))
	for name := range presets {
		names = append(names, name)
	}
	sort.Strings(names)

	promptMsg := "Select a preset to apply > "
	if action == "delete" {
		promptMsg = "Select a preset to delete > "
	}

	output, err := commandDeps.runFzf(
		[]string{"--ansi", "--prompt", promptMsg, "--no-info", "--reverse"},
		strings.Join(names, "\n"),
	)
	if err != nil {
		return "", err
	}

	selected := strings.TrimSpace(output)
	if selected == "" {
		return "", ErrUserCancelled
	}

	if _, ok := presets[selected]; !ok {
		return "", fmt.Errorf("preset not found: %s", selected)
	}

	return selected, nil
}

func selectForAdd(allSubcommands, currentlyAllowed []string, ctx string) ([]string, error) {
	allowedSet := make(map[string]bool)
	for _, s := range currentlyAllowed {
		allowedSet[s] = true
	}

	var notAllowed []string
	for _, sub := range allSubcommands {
		if !allowedSet[sub] {
			notAllowed = append(notAllowed, sub)
		}
	}

	if len(notAllowed) == 0 {
		return nil, errors.New("all subcommands are already allowed")
	}

	return selectWithFzf(notAllowed, ctx, "add")
}

func selectForRemove(currentlyAllowed []string, ctx string) ([]string, error) {
	if len(currentlyAllowed) == 0 {
		return nil, errors.New("no subcommands to remove")
	}

	return selectWithFzf(currentlyAllowed, ctx, "remove")
}

func removeFromList(list, toRemove []string) []string {
	removeSet := make(map[string]bool)
	for _, item := range toRemove {
		removeSet[item] = true
	}

	var result []string
	for _, item := range list {
		if !removeSet[item] {
			result = append(result, item)
		}
	}

	return result
}

func mergeUnique(existing, additions []string) []string {
	seen := make(map[string]bool)
	for _, item := range existing {
		seen[item] = true
	}
	result := make([]string, len(existing))
	copy(result, existing)
	for _, item := range additions {
		if !seen[item] {
			seen[item] = true
			result = append(result, item)
		}
	}
	return result
}

func selectWithFzf(subcommands []string, ctx string, mode string) ([]string, error) {
	input := strings.Join(subcommands, "\n")

	var promptMsg string
	switch mode {
	case "add":
		promptMsg = "Select subcommands to ADD > "
	case "remove":
		promptMsg = "Select subcommands to REMOVE > "
	case "create":
		promptMsg = "Select subcommands for preset > "
	default:
		promptMsg = "Select subcommands > "
	}

	output, err := commandDeps.runFzf(
		[]string{
			"--multi",
			"--ansi",
			"--prompt", promptMsg,
			"--header", fmt.Sprintf("Context: %s%s%s | TAB: toggle | ENTER: confirm | ESC: cancel", constants.ANSI_BOLD_RED, ctx, constants.ANSI_RESET),
			"--reverse",
			"--marker", "▶ ",
			"--no-info",
		},
		input,
	)
	if err != nil {
		return nil, err
	}

	var selected []string
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			selected = append(selected, line)
		}
	}

	return selected, nil
}
