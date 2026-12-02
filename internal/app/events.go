package app

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/badilhq/badil/internal/forge"
	"github.com/badilhq/badil/internal/lifecycle"
)

// SyncTimeout caps each config sync run (a push to the gitops default
// branch, or Sync), counted from when the run holds the syncer's guard.
const SyncTimeout = 10 * time.Minute

// OnPullRequest reconciles the PR of a pull_request event whose action is
// opened, reopened, synchronize, labeled, unlabeled or closed, in a
// background job (startReconcile). Any other action starts nothing.
func (a *App) OnPullRequest(ctx context.Context, e forge.PullRequestEvent) {
	switch e.Action {
	case "opened", "reopened", "synchronize", "labeled", "unlabeled", "closed":
		a.startReconcile(ctx, e)
	}
}

// redeployCommand is the comment that redeploys a PR's preview, and
// redeployName the command's name in its log lines and metric.
const (
	redeployCommand = "/preview redeploy"
	redeployName    = "redeploy"
)

// Results of a PR comment command, the result of its log line and metric.
const (
	commandQueued  = "queued"
	commandRefused = "refused"
	commandIgnored = "ignored"
	commandFailed  = "failed"
)

// OnComment runs the /preview redeploy command of an issue_comment event: a
// created comment, on a pull request, whose whole body is the command. Any
// other comment is ignored, unlogged. A command on a closed PR is logged and
// counted as ignored. Otherwise a background job (RunJob) checks that the
// commenter has write access to the repo, then queues a forced reconcile of
// the PR (QueueReconcile); a commenter without it, or a failed check, queues
// nothing. No forge call runs on the webhook request.
func (a *App) OnComment(ctx context.Context, e forge.CommentEvent) {
	if e.Action != "created" || !e.PullRequest || strings.TrimSpace(e.Body) != redeployCommand {
		return
	}
	if !e.Open {
		a.logCommand(ctx, slog.LevelInfo, e, commandIgnored, slog.String("reason", "closed pr"))
		return
	}
	a.RunJob(ctx, func(rec any) {
		slog.ErrorContext(ctx, "pr command panicked",
			slog.String("repo", e.FullName),
			slog.Int("pr_number", e.Number),
			slog.String("command", redeployName),
			slog.String("commenter", e.Commenter),
			slog.Any("panic", rec),
		)
	}, func(jctx context.Context) {
		ok, err := a.forge.CanWrite(jctx, e.Owner, e.Repo, e.Commenter)
		switch {
		case err != nil:
			a.logCommand(jctx, slog.LevelError, e, commandFailed, slog.String("error", err.Error()))
		case !ok:
			a.logCommand(jctx, slog.LevelInfo, e, commandRefused,
				slog.String("reason", "commenter without write access"))
		default:
			a.QueueReconcile(jctx, redeployEvent(e), func(lifecycle.ReconcileResult) {})
			a.logCommand(jctx, slog.LevelInfo, e, commandQueued)
		}
	})
}

// redeployEvent is the forced reconcile of the PR of a /preview redeploy
// command.
func redeployEvent(e forge.CommentEvent) lifecycle.Event {
	return lifecycle.Event{
		Target: lifecycle.Target{Owner: e.Owner, Repo: e.Repo, FullName: e.FullName, Number: e.Number},
		Action: redeployName,
		Force:  true,
	}
}

// logCommand logs the pr command line of e at level with result and extra,
// and counts it.
func (a *App) logCommand(
	ctx context.Context, level slog.Level, e forge.CommentEvent, result string, extra ...slog.Attr,
) {
	attrs := append([]slog.Attr{
		slog.String("repo", e.FullName),
		slog.Int("pr_number", e.Number),
		slog.String("command", redeployName),
		slog.String("commenter", e.Commenter),
		slog.String("result", result),
	}, extra...)
	slog.LogAttrs(ctx, level, "pr command", attrs...)
	a.metrics.PRCommand(redeployName, result)
}

// OnPush starts a config sync in the background for a push to the gitops
// repo's default branch that did not delete it, once the store is told to
// check the remote on its next read. Any other push is ignored.
func (a *App) OnPush(ctx context.Context, e forge.PushEvent) {
	repo := e.FullName
	reason := ""
	switch {
	case !strings.EqualFold(repo, a.store.FullName()):
		reason = "not the gitops repo"
	case e.Ref != "refs/heads/"+e.DefaultBranch:
		reason = "not the default branch"
	case e.Deleted:
		reason = "branch deleted"
	}
	attrs := []any{
		slog.String("repo", repo),
		slog.String("ref", e.Ref),
		slog.String("after", e.After),
		slog.Bool("deleted", e.Deleted),
	}
	if reason != "" {
		attrs = append(attrs, slog.String("reason", reason))
	}
	slog.InfoContext(ctx, "webhook push", attrs...)
	if reason == "" {
		a.store.Invalidate()
		a.startPushSync(ctx)
	}
}

// startPushSync runs the push config sync in the background, tracked for
// WaitBackground. It does not take the job queue: the syncer's guard
// serializes it with the other config syncs, and caps it at SyncTimeout from
// when it holds the guard. Its context is detached from ctx's cancellation.
func (a *App) startPushSync(ctx context.Context) {
	sctx := context.WithoutCancel(ctx)
	a.Go(func() {
		defer func() {
			if rec := recover(); rec != nil {
				slog.ErrorContext(sctx, "config sync panicked",
					slog.String("trigger", lifecycle.TriggerPush),
					slog.Any("panic", rec),
				)
			}
		}()
		a.syncer.Push(sctx)
	})
}

// Sync syncs every preview, or the preview slug when it is not empty, with
// badil.yaml (lifecycle.Syncer.Sync), waiting for the config sync guard.
func (a *App) Sync(ctx context.Context, slug string) (lifecycle.SyncReport, error) {
	return a.syncer.Sync(ctx, slug)
}
