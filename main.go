package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"text/tabwriter"

	"github.com/BurntSushi/toml"
)

type Config struct {
	Cleaners map[string]Cleaner `toml:"cleaners"`
}

type Cleaner struct {
	Description string `toml:"description"`
	Requires    string `toml:"requires"`
	Cmd         string `toml:"cmd"`
	MacOS       string `toml:"macos"`
	Linux       string `toml:"linux"`
	Windows     string `toml:"windows"`
}

func resolveCmd(cleaner Cleaner, goos string) (string, bool) {
	switch goos {
	case "darwin":
		if cleaner.MacOS != "" {
			return cleaner.MacOS, true
		}
	case "linux":
		if cleaner.Linux != "" {
			return cleaner.Linux, true
		}
	case "windows":
		if cleaner.Windows != "" {
			return cleaner.Windows, true
		}
	}

	if cleaner.Cmd != "" {
		return cleaner.Cmd, true
	}
	return "", false
}

func sortedNames(cleaners map[string]Cleaner) []string {
	names := make([]string, 0, len(cleaners))
	for name := range cleaners {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func resolveTargets(cleaners map[string]Cleaner, requested []string) ([]string, error) {
	if len(requested) == 0 {
		return sortedNames(cleaners), nil
	}

	for _, name := range requested {
		if _, ok := cleaners[name]; !ok {
			return nil, fmt.Errorf("unknown cleaner %q (run `anvil cache list` to see available cleaners)", name)
		}
	}
	return requested, nil
}

func findConfigPath(explicit string) (string, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err != nil {
			return "", fmt.Errorf("config not found at %q: %w", explicit, err)
		}
		return explicit, nil
	}

	candidates := []string{"anvil.toml"}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".config", "anvil", "anvil.toml"))
	}
	if cfgDir, err := os.UserConfigDir(); err == nil {
		candidates = append(candidates, filepath.Join(cfgDir, "anvil", "anvil.toml"))
	}

	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}

	return "", errors.New("no anvil.toml found (checked ./anvil.toml and ~/.config/anvil/anvil.toml)")
}

func loadConfig(path string) (Config, error) {
	var cfg Config
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return cfg, fmt.Errorf("failed to parse %s: %w", path, err)
	}
	return cfg, nil
}

func toolExists(bin string) bool {
	if bin == "" {
		return true
	}
	_, err := exec.LookPath(bin)
	return err == nil
}

func execShell(rawCmd string, goos string) error {
	var cmd *exec.Cmd
	if goos == "windows" {
		cmd = exec.Command("cmd", "/C", rawCmd)
	} else {
		cmd = exec.Command("sh", "-c", rawCmd)
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func runCleaner(name string, c Cleaner, goos string, dryRun bool) error {
	rawCmd, ok := resolveCmd(c, goos)
	if !ok {
		fmt.Printf("[skip] %s: not configured for %s\n", name, goos)
		return nil
	}

	if !toolExists(c.Requires) {
		fmt.Printf("[skip] %s: '%s' not found in PATH\n", name, c.Requires)
		return nil
	}

	if dryRun {
		fmt.Printf("[dry-run] %s: %s\n", name, rawCmd)
		return nil
	}

	fmt.Printf("[run] %s\n", name)
	return execShell(rawCmd, goos)
}

func clearCache(cfg Config, requested []string, goos string, dryRun bool) error {
	if len(cfg.Cleaners) == 0 {
		fmt.Println("No cleaners configured.")
		return nil
	}

	targets, err := resolveTargets(cfg.Cleaners, requested)
	if err != nil {
		return err
	}

	for _, name := range targets {
		if err := runCleaner(name, cfg.Cleaners[name], goos, dryRun); err != nil {
			return fmt.Errorf("%s failed: %w", name, err)
		}
	}
	return nil
}

func listCache(cfg Config, goos string) {
	if len(cfg.Cleaners) == 0 {
		fmt.Println("No cleaners configured.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "NAME\tREQUIRES\tSTATUS\tDESCRIPTION")

	for _, name := range sortedNames(cfg.Cleaners) {
		c := cfg.Cleaners[name]
		req := c.Requires
		if req == "" {
			req = "-"
		}

		status := "ready"
		if _, ok := resolveCmd(c, goos); !ok {
			status = "unsupported-os"
		} else if !toolExists(c.Requires) {
			status = "missing-tool"
		}

		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", name, req, status, c.Description)
	}
	_ = w.Flush()
}

func printUsage() {
	fmt.Println(`anvil - clean toolchain caches and build garbage

Usage:
  anvil cache clear [flags] [tools...]   Clear all cleaners or specified ones
  anvil cache list  [flags]              List configured cleaners

Flags:
  --dry-run, -n   Print commands without executing (clear only)
  --config,  -c   Path to anvil.toml`)
}

func loadResolvedConfig(explicitPath string) (Config, error) {
	path, err := findConfigPath(explicitPath)
	if err != nil {
		return Config{}, err
	}
	return loadConfig(path)
}

func runCacheCmd(args []string, goos string) error {
	if len(args) == 0 {
		printUsage()
		return errors.New("missing cache subcommand (expected: clear, list)")
	}

	switch args[0] {
	case "clear":
		fs := flag.NewFlagSet("clear", flag.ContinueOnError)
		dryRun := fs.Bool("dry-run", false, "preview commands without running")
		dryRunShort := fs.Bool("n", false, "preview commands without running")
		cfgPath := fs.String("config", "", "path to anvil.toml")
		cfgPathShort := fs.String("c", "", "path to anvil.toml")

		if err := fs.Parse(args[1:]); err != nil {
			return err
		}

		explicitCfg := *cfgPath
		if explicitCfg == "" {
			explicitCfg = *cfgPathShort
		}

		cfg, err := loadResolvedConfig(explicitCfg)
		if err != nil {
			return err
		}
		return clearCache(cfg, fs.Args(), goos, *dryRun || *dryRunShort)

	case "list":
		fs := flag.NewFlagSet("list", flag.ContinueOnError)
		cfgPath := fs.String("config", "", "path to anvil.toml")
		cfgPathShort := fs.String("c", "", "path to anvil.toml")

		if err := fs.Parse(args[1:]); err != nil {
			return err
		}

		explicitCfg := *cfgPath
		if explicitCfg == "" {
			explicitCfg = *cfgPathShort
		}

		cfg, err := loadResolvedConfig(explicitCfg)
		if err != nil {
			return err
		}
		listCache(cfg, goos)
		return nil

	case "-h", "--help", "help":
		printUsage()
		return nil

	default:
		return fmt.Errorf("unknown cache subcommand %q", args[0])
	}
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	var err error
	switch os.Args[1] {
	case "cache":
		err = runCacheCmd(os.Args[2:], runtime.GOOS)
	case "-h", "--help", "help":
		printUsage()
	default:
		printUsage()
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
