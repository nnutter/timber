package foreach

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nnutter/timber/internal/timber"
)

const (
	desktopTerminalPrefix = "herdr-desktop:"
	desktopRoleFile       = "desktop-role"
)

type herdrDesktop struct {
	command Command
	core    string
	key     string
}

type desktopSpace struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Machine string `json:"machine"`
	Tabs    []struct {
		Name      string `json:"name"`
		Terminals []struct {
			Address string `json:"terminal"`
			Pane    string `json:"pane"`
		} `json:"terminals"`
	} `json:"tabs"`
}

type desktopTerminal struct {
	State      string               `json:"state"`
	Status     desktopStatus        `json:"status"`
	PID        int                  `json:"pid"`
	Exit       int                  `json:"exit_code"`
	Foreground *terminalProcessInfo `json:"foreground"`
}

type desktopStatus string

func (s *desktopStatus) UnmarshalJSON(data []byte) error {
	if jsontext.Value(data).Kind() == '{' {
		var status struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal(data, &status); err != nil {
			return err
		}
		*s = desktopStatus(status.State)
		return nil
	}
	return json.Unmarshal(data, (*string)(s))
}

func newHerdrDesktop(ctx context.Context, command Command) (*herdrDesktop, error) {
	desktop := new(herdrDesktop{command: command, core: "herdr-core"})
	if command(ctx, desktop.core).Err != nil {
		desktop.core = "hc"
	}
	if _, err := desktop.output(ctx, "herdr-app", "status"); err != nil {
		return nil, err
	}
	var status struct {
		Core struct {
			ID string `json:"id"`
		} `json:"core"`
	}
	if err := desktop.decode(ctx, &status, desktop.core, "server", "status", "--json"); err != nil {
		return nil, err
	}
	if status.Core.ID == "" {
		return nil, errors.New("missing Herdr Core ID in server status")
	}
	desktop.key = desktopTerminalPrefix + status.Core.ID + ":"
	return desktop, nil
}

func (d *herdrDesktop) action(ctx context.Context, result any, action string, args map[string]any) error {
	payload, err := json.Marshal(args)
	if err != nil {
		return err
	}
	return d.decode(ctx, result, "herdr-app", "do", action, string(payload))
}

func (d *herdrDesktop) decode(ctx context.Context, result any, executable, operation string, args ...string) error {
	data, err := d.output(ctx, executable, operation, args...)
	if err != nil {
		return err
	}
	if result == nil {
		return nil
	}
	if err := json.Unmarshal(data, result); err != nil {
		return fmt.Errorf("decode %s %s response: %w", executable, operation, err)
	}
	return nil
}

func (d *herdrDesktop) findSpace(ctx context.Context, label string) (string, error) {
	spaces, err := d.spaces(ctx)
	if err != nil {
		return "", err
	}
	var id string
	for _, space := range spaces {
		if space.Machine != "" {
			continue
		}
		if space.Name != label {
			continue
		}
		if id != "" {
			return "", fmt.Errorf("multiple local Herdr Desktop spaces named %q", label)
		}
		id = space.ID
	}
	return id, nil
}

func (d *herdrDesktop) orderSplit(ctx context.Context, pane string, anchor any, direction string) error {
	if direction != "left" {
		return nil
	}
	if pane == "" {
		return errors.New("missing split pane ID in Herdr Desktop response")
	}
	return d.action(ctx, nil, "pane.swap", map[string]any{"pane": pane, "target": anchor})
}

func (d *herdrDesktop) output(ctx context.Context, executable, operation string, args ...string) ([]byte, error) {
	cmd := d.command(ctx, executable, append([]string{operation}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w %s", executable, operation, err, strings.TrimSpace(stderr.String()))
	}
	return data, nil
}

func (d *herdrDesktop) pane(ctx context.Context, workspace, address string) (string, error) {
	spaces, err := d.spaces(ctx)
	if err != nil {
		return "", err
	}
	for _, space := range spaces {
		if space.ID == workspace {
			return desktopPaneID(space, address)
		}
	}
	return "", fmt.Errorf("could not find Herdr Desktop space %s", workspace)
}

func (d *herdrDesktop) spaces(ctx context.Context) ([]desktopSpace, error) {
	var layout struct {
		Spaces []desktopSpace `json:"spaces"`
	}
	err := d.decode(ctx, &layout, "herdr-app", "ls")
	return layout.Spaces, err
}

func (d *herdrDesktop) terminal(ctx context.Context, address string) (desktopTerminal, error) {
	var terminal desktopTerminal
	err := d.decode(ctx, &terminal, d.core, "get", "--json", address)
	return terminal, err
}

func (d *herdrDesktop) worktreePanes(ctx context.Context, workspace string) (map[string]worktreePanes, error) {
	spaces, err := d.spaces(ctx)
	if err != nil {
		return nil, err
	}
	for _, space := range spaces {
		if space.ID == workspace {
			return desktopWorktrees(d.key, space)
		}
	}
	return nil, fmt.Errorf("could not find Herdr Desktop space %s", workspace)
}

func desktopPaneID(space desktopSpace, address string) (string, error) {
	for _, tab := range space.Tabs {
		for _, terminal := range tab.Terminals {
			if terminal.Address == address {
				return terminal.Pane, nil
			}
		}
	}
	return "", fmt.Errorf("could not find a pane for Herdr Desktop terminal %s in the batch space", address)
}

func desktopWorktrees(key string, space desktopSpace) (map[string]worktreePanes, error) {
	byRepo := make(map[string]worktreePanes)
	for _, tab := range space.Tabs {
		var panes worktreePanes
		for _, terminal := range tab.Terminals {
			path := filepath.Join(filepath.Dir(commandTabSocket(key+terminal.Address)), desktopRoleFile)
			role, err := os.ReadFile(path)
			if err == nil {
				panes.add(terminal.Address, string(role))
				continue
			}
			if panes.anchor == "" {
				panes.anchor = terminal.Address
			}
		}
		if panes.anchor == "" {
			continue
		}
		if _, duplicate := byRepo[tab.Name]; duplicate {
			return nil, fmt.Errorf("multiple Herdr Desktop tabs named %q", tab.Name)
		}
		byRepo[tab.Name] = panes
	}
	return byRepo, nil
}

func launchHerdrDesktop(ctx context.Context, r *batchRun, label string, member timber.WorktreeRef, executable string, item job, task Task, anchor, direction string) (string, error) {
	d := r.herdr.desktop
	flag := "--command-tab"
	if task.Agent != "" {
		flag = "--agent-tab"
	}
	argv := []string{executable, WorkerCommand, "--status-id", item.statusID, flag, "--result-path", item.result, "--herdr-tab", d.key, member.Path, item.socket, "--"}
	argv = append(argv, task.arguments()...)
	terminal, err := createDesktopPane(ctx, r, label, member, argv, anchor, direction)
	if err != nil {
		return terminal, err
	}
	if task.Agent != "" {
		return terminal, waitForWorker(ctx, *r, terminal, item.statusID)
	}
	return terminal, waitForCommandTab(ctx, *r, terminal)
}

func createDesktopPane(ctx context.Context, r *batchRun, label string, member timber.WorktreeRef, argv []string, anchor, direction string) (string, error) {
	d := r.herdr.desktop
	var created struct {
		Space    string `json:"space"`
		Pane     string `json:"pane"`
		Terminal string `json:"terminal"`
	}
	options := map[string]any{"argv": argv}
	action := "pane.split"
	switch {
	case r.session == "":
		action = "space.new"
		options["name"], options["tab"], options["machine"] = label, member.Repo, ""
		options["folder"], options["focus"] = member.Path, false
	case anchor == "":
		action = "tab.new"
		options["space"], options["name"] = r.session, member.Repo
		options["folder"], options["focus"] = member.Path, false
	default:
		pane, err := d.pane(ctx, r.session, anchor)
		if err != nil {
			return "", err
		}
		options["pane"], options["direction"] = pane, "right"
	}
	if err := d.action(ctx, &created, action, options); err != nil {
		return "", err
	}
	if created.Terminal == "" {
		return "", errors.New("missing terminal ID in Herdr Desktop response")
	}
	if r.session == "" {
		r.session = created.Space
		if r.session == "" {
			return created.Terminal, errors.New("missing space ID in Herdr Desktop response")
		}
	}
	if action != "pane.split" {
		return created.Terminal, nil
	}
	return created.Terminal, d.orderSplit(ctx, created.Pane, options["pane"], direction)
}
