package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/layout"
	"github.com/mssoftjp/orxtr2/internal/model"
	"github.com/mssoftjp/orxtr2/internal/phase"
	"github.com/mssoftjp/orxtr2/internal/provider"
	"github.com/mssoftjp/orxtr2/internal/workspace"
)

type App struct {
	Broker model.Broker
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return New().Run(ctx, args, stdout, stderr)
}

func New() App {
	return App{Broker: provider.CLIBroker{}}
}

func (a App) Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage())
		return 1
	}
	switch args[0] {
	case "init":
		return a.runInit(args[1:], stdout, stderr)
	case "doctor":
		return a.runDoctor(ctx, stdout, stderr)
	case "run":
		return a.runRun(ctx, args[1:], stdout, stderr)
	case "show":
		return a.runShow(args[1:], stdout, stderr)
	default:
		fmt.Fprintln(stderr, usage())
		return 1
	}
}

func (a App) runInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	force := fs.Bool("f", false, "overwrite existing config")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	wd, _ := os.Getwd()
	ws, err := workspace.Resolve(context.Background(), wd)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	cfg, err := config.Init(ws.Root, *force)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "initialized %s with %d phases\n", config.Path(ws.Root), len(cfg.Phases))
	return 0
}

func (a App) runDoctor(ctx context.Context, stdout, stderr io.Writer) int {
	wd, _ := os.Getwd()
	ws, err := workspace.Resolve(ctx, wd)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	cfg, cfgErr := config.Load(ws.Root)
	if cfgErr != nil {
		if !errors.Is(cfgErr, os.ErrNotExist) {
			fmt.Fprintf(stderr, "config error: %s\n", cfgErr)
			return 1
		}
		cfg = config.Default(ws.Root)
	}
	if err := config.Validate(cfg); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	phases := config.ResolvePhases(cfg)
	l := layout.New(ws.Root)
	status, _ := readStatus(l.StatusPath)
	wt, _ := readWorktree(l.WorktreePath)
	fmt.Fprintf(stdout, "workspace: %s\n", ws.Root)
	fmt.Fprintf(stdout, "invocation_cwd: %s\n", ws.InvocationCWD)
	fmt.Fprintf(stdout, "git_repo: %v\n", ws.IsGitRepo)
	fmt.Fprintf(stdout, "config: %s (%s)\n", choose(cfgErr == nil, "loaded", "default"), config.Path(ws.Root))
	primaryProvider := cfg.DefaultProvider
	primaryStatus := "ok"
	if err := a.Broker.Check(ctx, primaryProvider); err != nil {
		primaryStatus = provider.Describe(err)
	}
	fmt.Fprintf(stdout, "provider: %s (%s)\n", primaryProvider, primaryStatus)
	if extras := additionalProviders(cfg, phases); len(extras) > 0 {
		fmt.Fprintf(stdout, "providers_additional: %s\n", strings.Join(extras, ", "))
	}
	fmt.Fprintf(stdout, "flow: %s\n", strings.Join(phaseNames(phases), " -> "))
	if status == nil {
		fmt.Fprintln(stdout, "current_run: none")
	} else {
		fmt.Fprintf(stdout, "current_run: %s phase=%s step=%d/%d\n", status.RunState, status.CurrentPhase, status.PhaseIndex, status.TotalPhases)
	}
	if wt != nil {
		fmt.Fprintf(stdout, "execution_root: %s\n", wt.ExecutionRoot)
		if strings.TrimSpace(wt.ManagedRoot) != "" {
			fmt.Fprintf(stdout, "worktree: %s (%s)\n", wt.Mode, wt.ManagedRoot)
		} else {
			fmt.Fprintf(stdout, "worktree: %s\n", wt.Mode)
		}
	} else if ws.IsGitRepo && cfg.Worktree.Enabled {
		fmt.Fprintln(stdout, "worktree: auto")
	} else {
		fmt.Fprintln(stdout, "worktree: in_place")
	}
	if len(cfg.Acceptance.Commands) == 0 {
		fmt.Fprintln(stdout, "acceptance: none")
	} else {
		fmt.Fprintf(stdout, "acceptance: %s\n", strings.Join(cfg.Acceptance.Commands, " | "))
	}
	return 0
}

func (a App) runRun(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	requestFile := fs.String("f", "", "read request from file")
	providerOverride := fs.String("provider", "", "override default provider")
	worktreeMode := fs.String("worktree", "auto", "auto or off")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	requestText, source, err := loadRequest(fs.Args(), *requestFile)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	wd, _ := os.Getwd()
	ws, err := workspace.Resolve(ctx, wd)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	cfg, err := config.Load(ws.Root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg = config.Default(ws.Root)
		} else {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	if *providerOverride != "" {
		cfg.DefaultProvider = *providerOverride
		cfg.Compiler.Provider = *providerOverride
		cfg.Router.Provider = *providerOverride
		for i := range cfg.Phases {
			if cfg.Phases[i].Kind == "agent" {
				cfg.Phases[i].Provider = *providerOverride
			}
		}
	}
	rt := phase.Runtime{Broker: a.Broker}
	result, err := rt.Run(ctx, phase.RunOptions{
		Request:       requestText,
		RequestSource: source,
		Config:        cfg,
		Workspace:     ws,
		Layout:        layout.New(ws.Root),
		ProviderHint:  cfg.DefaultProvider,
		WorktreeMode:  *worktreeMode,
	})
	if err != nil {
		fmt.Fprintf(stderr, "run failed: %s\n", err)
		fmt.Fprintln(stderr, "inspect the current state with: orxtr2 show status")
		return 1
	}
	fmt.Fprintf(stdout, "%s\n", result.SummaryMD)
	for _, warning := range result.Warnings {
		fmt.Fprintf(stdout, "warning: %s\n", warning)
	}
	return exitCode(result.TaskState)
}

func (a App) runShow(args []string, stdout, stderr io.Writer) int {
	wd, _ := os.Getwd()
	ws, err := workspace.Resolve(context.Background(), wd)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	l := layout.New(ws.Root)
	view := "status"
	if len(args) > 0 {
		view = args[0]
	}
	switch view {
	case "status":
		status, err := readStatus(l.StatusPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if status == nil {
			fmt.Fprintf(stdout, "no current run (%s)\n", l.StatusPath)
			return 0
		}
		wt, err := readWorktree(l.WorktreePath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "state: %s\n", status.RunState)
		fmt.Fprintf(stdout, "task_state: %s\n", firstOrNone(status.TaskState))
		fmt.Fprintf(stdout, "phase: %s (%d/%d)\n", firstOrNone(status.CurrentPhase), status.PhaseIndex, status.TotalPhases)
		fmt.Fprintf(stdout, "updated_at: %s\n", firstOrNone(status.UpdatedAt))
		fmt.Fprintf(stdout, "config: %s\n", config.Path(ws.Root))
		if wt != nil {
			fmt.Fprintf(stdout, "execution_root: %s\n", firstOrNone(status.ExecutionRoot))
			if strings.TrimSpace(status.WorktreeRoot) != "" {
				fmt.Fprintf(stdout, "worktree: %s (%s)\n", firstOrNone(status.WorktreeMode), status.WorktreeRoot)
			} else {
				fmt.Fprintf(stdout, "worktree: %s\n", firstOrNone(status.WorktreeMode))
			}
		}
		fmt.Fprintf(stdout, "summary: %s\n", firstOrNone(status.Summary))
		return 0
	case "detail":
		return printCurrentFile(stdout, stderr, l.DetailPath, "no current run detail")
	case "config":
		return printFile(stdout, stderr, config.Path(ws.Root))
	case "router":
		return printCurrentFile(stdout, stderr, l.LatestRouterPath, "no current router decision")
	case "phase":
		if len(args) < 2 {
			fmt.Fprintln(stderr, "show phase <name>")
			return 1
		}
		matches, _ := filepath.Glob(filepath.Join(l.PhasesDir, "*-"+args[1]))
		if len(matches) == 0 {
			fmt.Fprintf(stdout, "no current phase output for %s\n", args[1])
			return 0
		}
		fmt.Fprintln(stdout, matches[len(matches)-1])
		return 0
	default:
		fmt.Fprintln(stderr, "show [status|detail|config|router|phase <name>]")
		return 1
	}
}

func loadRequest(args []string, requestFile string) (string, string, error) {
	if strings.TrimSpace(requestFile) != "" {
		data, err := os.ReadFile(requestFile)
		if err != nil {
			return "", "", err
		}
		return string(data), "file", nil
	}
	if len(args) == 0 {
		return "", "", errors.New("request text or -f is required")
	}
	return strings.Join(args, " "), "inline", nil
}

func printFile(stdout, stderr io.Writer, path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_, _ = stdout.Write(data)
	return 0
}

func printCurrentFile(stdout, stderr io.Writer, path string, missingMessage string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintln(stdout, missingMessage)
			return 0
		}
		fmt.Fprintln(stderr, err)
		return 1
	}
	_, _ = stdout.Write(data)
	return 0
}

func usage() string {
	return "usage: orxtr2 <init|doctor|run|show>"
}

func exitCode(taskState string) int {
	switch taskState {
	case "done":
		return 0
	case "needs_input":
		return 2
	case "blocked":
		return 3
	case "retryable_error":
		return 4
	default:
		return 1
	}
}

func additionalProviders(cfg config.Config, phases []config.PhaseConfig) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, providerName := range []string{cfg.DefaultProvider, cfg.Compiler.Provider, cfg.Router.Provider} {
		seen[providerName] = struct{}{}
	}
	for _, phase := range phases {
		if phase.Kind != "agent" {
			continue
		}
		seen[phase.Provider] = struct{}{}
	}
	for providerName := range seen {
		if providerName == cfg.DefaultProvider || strings.TrimSpace(providerName) == "" {
			continue
		}
		out = append(out, providerName)
	}
	sort.Strings(out)
	return out
}

func phaseNames(phases []config.PhaseConfig) []string {
	names := make([]string, 0, len(phases))
	for _, phase := range phases {
		names = append(names, phase.Name)
	}
	return names
}

func choose[T any](cond bool, yes, no T) T {
	if cond {
		return yes
	}
	return no
}

func readStatus(path string) (*phase.Status, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var status phase.Status
	if err := json.Unmarshal(data, &status); err != nil {
		return nil, err
	}
	return &status, nil
}

func readWorktree(path string) (*phaseWorktreeInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var info phaseWorktreeInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

type phaseWorktreeInfo struct {
	Mode          string `json:"mode"`
	ExecutionRoot string `json:"execution_root"`
	ManagedRoot   string `json:"managed_root"`
}

func firstOrNone(value string) string {
	if strings.TrimSpace(value) == "" {
		return "none"
	}
	return value
}
