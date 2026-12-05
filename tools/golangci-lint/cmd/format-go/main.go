// Command format-go checks or applies the shared formatter policy with batched goimports.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/golangci/golangci-lint/v2/pkg/config"
	"github.com/golangci/golangci-lint/v2/pkg/exitcodes"
	"github.com/golangci/golangci-lint/v2/pkg/goformat"
	"github.com/golangci/golangci-lint/v2/pkg/goformatters/gofmt"
	"github.com/golangci/golangci-lint/v2/pkg/result"
	"github.com/golangci/golangci-lint/v2/pkg/result/processors"
	"github.com/spf13/viper"
)

func main() {
	os.Exit(command())
}

func command() int {
	configPath := flag.String("config", ".golangci-format.yaml", "Shared golangci-lint configuration")
	check := flag.Bool("check", false, "Report formatting differences without writing files")
	jsonOutput := flag.Bool("json", false, "Emit the check's diagnostics as JSON")
	flag.Parse()
	if *jsonOutput && !*check {
		fmt.Fprintln(os.Stderr, "--json requires --check")
		return exitcodes.Failure
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	issues, err := run(ctx, *configPath, flag.Args(), *check)
	if reportErr := report(issues, *jsonOutput); reportErr != nil {
		fmt.Fprintln(os.Stderr, reportErr)
		return exitcodes.Failure
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitcodes.Failure
	}
	if len(issues) > 0 {
		return exitcodes.IssuesFound
	}
	return exitcodes.Success
}

func report(issues []result.Issue, jsonOutput bool) error {
	if jsonOutput {
		return json.NewEncoder(os.Stdout).Encode(struct{ Issues []result.Issue }{issues})
	}
	for _, issue := range issues {
		if _, err := fmt.Fprintf(os.Stdout, "%s: %s (%s)\n", issue.Pos, issue.Text, issue.FromLinter); err != nil {
			return err
		}
	}
	return nil
}

func run(ctx context.Context, configPath string, paths []string, check bool) ([]result.Issue, error) {
	v := viper.New()
	v.SetConfigFile(configPath)
	if err := v.ReadInConfig(); err != nil {
		return nil, err
	}
	cfg := config.NewDefault()
	if err := v.Unmarshal(cfg); err != nil {
		return nil, err
	}
	if cfg.Version != "2" {
		return nil, fmt.Errorf("unsupported configuration version %q in %s", cfg.Version, configPath)
	}
	abs, err := filepath.Abs(configPath)
	if err != nil {
		return nil, err
	}
	cfg.SetConfigDir(filepath.Dir(abs))
	// Fail explicitly if policy grows beyond the formatters this command supports.
	for _, name := range cfg.Formatters.Enable {
		if name != "gofmt" && name != "goimports" {
			return nil, fmt.Errorf("unsupported formatter %q", name)
		}
	}
	switch cfg.Formatters.Exclusions.Generated {
	case "", config.GeneratedModeStrict, config.GeneratedModeLax, config.GeneratedModeDisable:
	default:
		return nil, fmt.Errorf("invalid formatter generated-file mode %q", cfg.Formatters.Exclusions.Generated)
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// Match golangci-lint's compiler selection, including goimports' Go subprocesses.
	if err := os.Setenv("GOTOOLCHAIN", runtime.Version()); err != nil {
		return nil, err
	}
	return formatFiles(ctx, cfg, paths, filepath.Join(filepath.Dir(executable), "goimports"), check)
}

func formatFiles(ctx context.Context, cfg *config.Config, paths []string, goimports string, check bool) ([]result.Issue, error) {
	opts, err := goformat.NewRunnerOptions(cfg, false, false, false)
	if err != nil {
		return nil, err
	}
	goFmtEnabled := slices.Contains(cfg.Formatters.Enable, "gofmt")
	goImportsEnabled := slices.Contains(cfg.Formatters.Enable, "goimports")
	if !goFmtEnabled && !goImportsEnabled {
		return nil, nil
	}
	matcher := processors.NewGeneratedFileMatcher(cfg.Formatters.Exclusions.Generated)
	formatter := gofmt.New(&cfg.Formatters.Settings.GoFmt)
	var files []string
	var findings []result.Issue
	for _, root := range paths {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			// Keep directory selection consistent with golangci-lint fmt.
			if entry.IsDir() {
				if name == "vendor" || name == "testdata" || name == "node_modules" || (strings.HasPrefix(name, ".") && name != ".") {
					return fs.SkipDir
				}
				return nil
			}
			if !entry.Type().IsRegular() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".go") {
				return nil
			}
			excluded, err := opts.MatchAnyPattern(path)
			if err != nil || excluded {
				return err
			}
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			generated, err := matcher.IsGeneratedFile(path, source)
			if err != nil || generated {
				return err
			}
			// Absolute paths cannot be interpreted as command-line flags.
			abs, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			if goFmtEnabled {
				formatted, err := formatter.Format(path, source)
				if err != nil {
					return fmt.Errorf("%s: %w", path, err)
				}
				if !bytes.Equal(source, formatted) {
					if check {
						findings = append(findings, result.Issue{
							FromLinter: "gofmt",
							Text:       "File needs Go formatting",
							Pos:        token.Position{Filename: abs, Line: firstDifferenceLine(source, formatted), Column: 1},
						})
					} else {
						info, err := entry.Info()
						if err != nil {
							return err
						}
						if err := os.WriteFile(path, formatted, info.Mode().Perm()); err != nil {
							return err
						}
					}
				}
			}
			if goImportsEnabled {
				files = append(files, abs)
			}
			return nil
		})
		if err != nil {
			return findings, err
		}
	}
	importFindings, err := formatImports(ctx, goimports, files, cfg.Formatters.Settings.GoImports.LocalPrefixes, check)
	return append(findings, importFindings...), err
}

func formatImports(ctx context.Context, goimports string, files, localPrefixes []string, check bool) ([]result.Issue, error) {
	mode := "-w"
	if check {
		mode = "-l"
	}
	args := []string{mode, "-local", strings.Join(localPrefixes, ",")}
	var findings []result.Issue
	// The official CLI reuses its import resolver across files. golangci-lint's
	// per-file imports.Process calls create a new resolver for each file instead.
	// Bound argument size while retaining that reuse, including on macOS.
	for len(files) > 0 {
		count, size := 0, 0
		for count < len(files) && size+len(files[count]) < 64*1024 {
			size += len(files[count]) + 1
			count++
		}
		batch := files[:count]
		cmd := exec.CommandContext(ctx, goimports, append(args, batch...)...)
		cmd.Stderr = os.Stderr
		if check {
			output, err := cmd.Output()
			if err != nil {
				return findings, fmt.Errorf("goimports: %w", err)
			}
			listed := string(output)
			// goimports lists the changed subset in argument order. Match whole
			// filenames so paths containing newline characters also work.
			for _, path := range batch {
				rest, found := strings.CutPrefix(listed, path+"\n")
				if found {
					findings = append(findings, result.Issue{
						FromLinter: "goimports",
						Text:       "File needs Go import organization",
						Pos:        token.Position{Filename: path, Line: 1, Column: 1},
					})
					listed = rest
				}
			}
			if listed != "" {
				return findings, fmt.Errorf("unexpected goimports output: %q", listed)
			}
		} else {
			cmd.Stdout = os.Stdout
			if err := cmd.Run(); err != nil {
				return nil, fmt.Errorf("goimports: %w", err)
			}
		}
		files = files[count:]
	}
	return findings, nil
}

func firstDifferenceLine(source, formatted []byte) int {
	line := 1
	for i := range min(len(source), len(formatted)) {
		if source[i] != formatted[i] {
			break
		}
		if source[i] == '\n' {
			line++
		}
	}
	return line
}
