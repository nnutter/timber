// Package cli assembles the Timber command tree. It depends on the
// application packages for operations and on the command packages for
// Cobra wiring. Application packages must not import this package.
package cli

import (
	"context"
	"io"
	"path/filepath"

	"github.com/spf13/cobra"

	clibump "github.com/nnutter/timber/internal/cli/bump"
	clicheck "github.com/nnutter/timber/internal/cli/check"
	cliComplete "github.com/nnutter/timber/internal/cli/complete"
	cliconfig "github.com/nnutter/timber/internal/cli/config"
	clicreate "github.com/nnutter/timber/internal/cli/create"
	cliforeach "github.com/nnutter/timber/internal/cli/foreach"
	"github.com/nnutter/timber/internal/cli/generate"
	cligit "github.com/nnutter/timber/internal/cli/git"
	clihooks "github.com/nnutter/timber/internal/cli/hooks"
	clilist "github.com/nnutter/timber/internal/cli/list"
	climove "github.com/nnutter/timber/internal/cli/move"
	clipr "github.com/nnutter/timber/internal/cli/pr"
	prcreate "github.com/nnutter/timber/internal/cli/pr/create"
	cliprune "github.com/nnutter/timber/internal/cli/prune"
	cliquotas "github.com/nnutter/timber/internal/cli/quotas"
	cliremove "github.com/nnutter/timber/internal/cli/remove"
	clirepo "github.com/nnutter/timber/internal/cli/repo"
	repoadd "github.com/nnutter/timber/internal/cli/repo/add"
	repofix "github.com/nnutter/timber/internal/cli/repo/fix"
	repogrep "github.com/nnutter/timber/internal/cli/repo/grep"
	repoimport "github.com/nnutter/timber/internal/cli/repo/import"
	repoinit "github.com/nnutter/timber/internal/cli/repo/init"
	repolist "github.com/nnutter/timber/internal/cli/repo/list"
	reporemove "github.com/nnutter/timber/internal/cli/repo/remove"
	reporename "github.com/nnutter/timber/internal/cli/repo/rename"
	clireview "github.com/nnutter/timber/internal/cli/review"
	clistack "github.com/nnutter/timber/internal/cli/stack"
	stackadd "github.com/nnutter/timber/internal/cli/stack/add"
	stackinit "github.com/nnutter/timber/internal/cli/stack/init"
	stackprune "github.com/nnutter/timber/internal/cli/stack/prune"
	stackpush "github.com/nnutter/timber/internal/cli/stack/push"
	stackrebase "github.com/nnutter/timber/internal/cli/stack/rebase"
	stackremove "github.com/nnutter/timber/internal/cli/stack/remove"
	stacksubmit "github.com/nnutter/timber/internal/cli/stack/submit"
	stackview "github.com/nnutter/timber/internal/cli/stack/view"
	cliswitch "github.com/nnutter/timber/internal/cli/switch"
	clitodo "github.com/nnutter/timber/internal/cli/todo"
	"github.com/nnutter/timber/internal/cli/worktreeoutput"
	"github.com/nnutter/timber/internal/display"
	"github.com/nnutter/timber/internal/timber"
	coreconfig "github.com/nnutter/timber/internal/timber/config"
)

// Commands assembles the Timber command tree from application operations.
func Commands(runtime timber.Runtime) []*cobra.Command {
	runtime.RepoPrompter = bubbleteaRepoPrompter{}
	renderStatus := func(message string) string { return display.StatusStyle.Render(message) }
	renderWarning := func(message string) string { return display.WarningStyle.Render(message) }
	createReporters := timber.CreateReporters{
		SetupPrompt:  setupPrompter{},
		SetupWarning: reportSetupWarning,
		Created: func(output io.Writer, path string) error {
			return worktreeoutput.ReportCreated(output, renderStatus, path)
		},
	}
	pruneReporters := timber.PruneReporters{
		DryRun: func(output io.Writer, name, repo, path string) error {
			return worktreeoutput.ReportPruneDryRun(output, renderStatus, name, repo, path)
		},
		Removal: func(output io.Writer, name, shortHash, path string, current bool) error {
			return worktreeoutput.ReportRemoval(output, renderStatus, renderWarning, name, shortHash, path, current)
		},
	}
	create := func(ctx context.Context, input io.Reader, output io.Writer, repoName, raw, explicitPath string, hasExplicitPath bool, upstream string) (string, error) {
		return runtime.CreateManagedWorktree(ctx, input, output, repoName, raw, explicitPath, hasExplicitPath, upstream, createReporters)
	}
	createMember := func(ctx context.Context, input io.Reader, output io.Writer, repoName, name, upstream string) (string, error) {
		reporters := createReporters
		reporters.Created = func(io.Writer, string) error { return nil }
		return runtime.CreateManagedWorktree(ctx, input, output, repoName, name, "", false, upstream, reporters)
	}
	completeRepo := cliComplete.RegisteredRepoNames(runtime)
	completeRepoFlag := func(command *cobra.Command, _ []string, prefix string) ([]string, cobra.ShellCompDirective) {
		return completeRepo(command, nil, prefix)
	}
	createDeps := clicreate.Dependencies{
		Create:       create,
		CreateMember: createMember,
		ReportPath:   runtime.ReportCreatedWorktreePath,
		Complete:     cliComplete.CreateArgs(runtime),
		CompleteRepo: completeRepoFlag,
	}
	return []*cobra.Command{
		clibump.New(clibump.Dependencies{
			Bump: func(ctx context.Context, input io.Reader, output io.Writer, raw string, request clibump.Request) (clibump.Result, error) {
				result, err := runtime.BumpTag(ctx, input, output, timber.TagBump{
					Raw:     raw,
					Kind:    request.Kind,
					Pattern: request.Pattern,
					NoPush:  request.NoPush,
					Release: request.Release,
					NoOpen:  request.NoOpen,
				})
				if err != nil {
					return clibump.Result{}, err
				}
				return clibump.Result{Tag: result.Tag, ReleaseURL: result.ReleaseURL}, nil
			},
			Complete: cliComplete.QualifiedWorktreeNames(runtime),
		}),
		clicheck.New(runtime.CurrentDirectory),
		cliconfig.New(runtime),
		clicreate.New(createDeps),
		clicreate.NewBatch(createDeps),
		cliforeach.New(cliforeach.Dependencies{
			Runtime:      runtime,
			CreateMember: createMember,
			Complete:     cliComplete.BatchNames(runtime),
			CompleteRepo: completeRepoFlag,
		}),
		cliforeach.NewWorker(),
		clilist.New(clilist.Dependencies{
			List: func(ctx context.Context, stdout io.Writer, options timber.ListOptions) error {
				return runtime.ListWorktrees(ctx, stdout, options, timber.ListRenderers{
					Table:     clilist.ReportTable,
					Batches:   clilist.ReportBatches,
					JSON:      clilist.ReportJSON,
					Locations: clilist.ReportLocations,
				})
			},
			Complete: cliComplete.RepoQualifiers(runtime),
		}),
		clilist.NewStatus(runtime.WorktreeStatus),
		climove.New(climove.Dependencies{
			Move:          runtime.MoveWorktree,
			Complete:      cliComplete.MoveArgs(runtime),
			RenderStatus:  renderStatus,
			RenderWarning: renderWarning,
		}),
		cliprune.New(cliprune.Dependencies{
			Prune: func(input io.Reader, output io.Writer, repoArg string, prompt, dryRun bool) error {
				return runtime.PruneWorktrees(input, output, repoArg, prompt, dryRun, huhWorktreePrompter{}, pruneReporters)
			},
			Complete: cliComplete.RepoQualifiers(runtime),
		}),
		cliremove.New(cliremove.Dependencies{
			Remove:        runtime.RemoveWorktree,
			Complete:      cliComplete.QualifiedWorktreeNames(runtime),
			CompleteRepo:  completeRepoFlag,
			RenderStatus:  renderStatus,
			RenderWarning: renderWarning,
		}),
		clipr.New(
			prcreate.New(prcreate.Dependencies{
				Create: func(ctx context.Context, input io.Reader, raw string, draft prcreate.Draft) (string, error) {
					return runtime.CreatePullRequest(ctx, input, timber.PullRequestDraft{
						Raw:         raw,
						Title:       draft.Title,
						Body:        draft.Body,
						Base:        draft.Base,
						Draft:       draft.Draft,
						AutoMerge:   draft.AutoMerge,
						MergeMethod: draft.MergeMethod,
					})
				},
				Complete: cliComplete.QualifiedWorktreeNames(runtime),
			}),
		),
		clirepo.New(
			repoadd.New(repoadd.Dependencies{
				Add:          runtime.AddRepo,
				RenderStatus: renderStatus,
			}),
			repoimport.New(repoimport.Dependencies{
				Import:        runtime.ImportRepo,
				HomeDirectory: runtime.HomeDirectory,
				RenderStatus:  renderStatus,
				RenderWarning: renderWarning,
			}),
			repofix.New(repofix.Dependencies{
				Fix:          runtime.FixRepos,
				RenderStatus: renderStatus,
			}),
			repogrep.New(repogrep.Dependencies{
				Grep:          runtime.GrepRepos,
				CompleteRepos: completeRepoFlag,
				RenderWarning: renderWarning,
			}),
			repoinit.New(repoinit.Dependencies{
				Init:             runtime.InitRepo,
				CompleteArgs:     cliComplete.RepoInitArguments(),
				CompleteBranches: cliComplete.InitialBranches(),
				RenderStatus:     renderStatus,
			}),
			repolist.New(runtime.ListRepos),
			reporemove.New(runtime.RemoveRepo, cliComplete.RegisteredRepoNames(runtime), renderStatus),
			reporename.New(reporename.Dependencies{
				Rename:       runtime.RenameRepo,
				Complete:     cliComplete.RepoRenameArguments(runtime),
				RenderStatus: renderStatus,
			}),
		),
		clihooks.New(runtime.CurrentDirectory),
		clireview.New(runtime.CurrentDirectory, runtime.HomeDirectory, runtime.ReviewSkillContent, func() (coreconfig.Models, error) {
			return coreconfig.LoadModels(filepath.Join(runtime.ConfigHome, "timber", "model.json"))
		}),
		clistack.New(
			stackadd.New(stackadd.Dependencies{
				Add: func(ctx context.Context, input io.Reader, output io.Writer, name string) (string, error) {
					return runtime.StackAdd(ctx, input, output, name, createReporters)
				},
				ReportPath: runtime.ReportCreatedWorktreePath,
			}),
			stackinit.New(stackinit.Dependencies{
				Init: func(ctx context.Context, input io.Reader, output io.Writer, rawArgs []string, options stackinit.Options) (string, error) {
					return runtime.StackInit(ctx, input, output, rawArgs, timber.StackInitOptions{
						Base: options.Base,
					}, createReporters)
				},
				ReportPath: runtime.ReportCreatedWorktreePath,
				Complete:   cliComplete.CreateArgs(runtime),
			}),
			stackprune.New(stackprune.Dependencies{
				Prune: func(ctx context.Context, input io.Reader, output io.Writer, raw string, options stackprune.Options) error {
					return runtime.StackPrune(ctx, input, output, raw, timber.StackPruneOptions{
						Force:  options.Force,
						DryRun: options.DryRun,
					}, pruneReporters)
				},
				Complete: cliComplete.QualifiedWorktreeNames(runtime),
			}),
			stackpush.New(stackpush.Dependencies{
				Push: func(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, options stackpush.Options) error {
					return runtime.StackPush(ctx, stdin, stdout, stderr, timber.StackPushOptions{
						Remote:   options.Remote,
						NoAtomic: options.NoAtomic,
					})
				},
			}),
			stackrebase.New(stackrebase.Dependencies{
				Rebase: func(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, options stackrebase.Options) error {
					return runtime.StackRebase(ctx, stdin, stdout, stderr, timber.StackRebaseOptions{
						Upstack:               options.Upstack,
						Downstack:             options.Downstack,
						NoTrunk:               options.NoTrunk,
						Remote:                options.Remote,
						CommitterDateIsAuthor: options.CommitterDateIsAuthor,
						Continue:              options.Continue,
						Abort:                 options.Abort,
					})
				},
			}),
			stackremove.New(stackremove.Dependencies{
				Remove:        runtime.StackRemove,
				Complete:      cliComplete.QualifiedWorktreeNames(runtime),
				RenderStatus:  renderStatus,
				RenderWarning: renderWarning,
			}),
			stacksubmit.New(stacksubmit.Dependencies{
				Submit: func(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, options stacksubmit.Options) error {
					return runtime.StackSubmit(ctx, stdin, stdout, stderr, timber.StackSubmitOptions{
						Auto:     options.Auto,
						Open:     options.Open,
						Draft:    options.Draft,
						Remote:   options.Remote,
						NoAtomic: options.NoAtomic,
					})
				},
			}),
			stackview.New(stackview.Dependencies{
				View: runtime.StackView,
			}),
		),
		cliswitch.New(cliswitch.Dependencies{
			Resolve:        runtime.ResolveSwitchWorktree,
			Create:         create,
			ConfigureHooks: runtime.ConfigureWorktreeHooks,
			ReportPath:     runtime.ReportSwitchWorktreePath,
			Complete:       cliComplete.QualifiedWorktreeNames(runtime),
		}),
		todoCommand(runtime),
		cligit.New(cligit.Dependencies{
			CurrentDirectory:   runtime.CurrentDirectory,
			Command:            runtime.NewCommand,
			ResolveSelector:    runtime.ResolveGitSelector,
			ResolveGitDir:      runtime.GitDirForDirectory,
			CompleteWorktrees:  cliComplete.QualifiedWorktreeNames(runtime),
			CompleteRepoSuffix: cliComplete.RepoSuffix(runtime),
		}),
		cliquotas.New(cliquotas.Dependencies{}),
		generate.New(runtime.DataHome),
	}
}

// todoCommand connects the TODO CLI to worktree selection and process state.
func todoCommand(runtime timber.Runtime) *cobra.Command {
	return clitodo.New(clitodo.Dependencies{
		CurrentDirectory:  runtime.CurrentDirectory,
		HomeDirectory:     runtime.HomeDirectory,
		Environment:       runtime.Environment,
		SkillContent:      runtime.TodoSkillContent,
		Command:           runtime.NewCommand,
		Complete:          cliComplete.QualifiedTodoNames(runtime),
		RenderStatus:      func(message string) string { return display.StatusStyle.Render(message) },
		ResolveGitDir:     runtime.ResolveTodoGitDir,
		ResolveRepoGitDir: runtime.ResolveTodoRepoGitDir,
	})
}
