package main

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/badilhq/badil/internal/app"
	"github.com/badilhq/badil/internal/config"
	expirykube "github.com/badilhq/badil/internal/expiry/kube"
	"github.com/badilhq/badil/internal/forge"
	forgegithub "github.com/badilhq/badil/internal/forge/github"
	"github.com/badilhq/badil/internal/metrics"
	"github.com/badilhq/badil/internal/namespace"
	"github.com/badilhq/badil/internal/server"
	"github.com/badilhq/badil/internal/status"
	statuskube "github.com/badilhq/badil/internal/status/kube"
	"github.com/badilhq/badil/internal/store"
)

// shutdownTimeout bounds graceful shutdown: draining in-flight requests and
// then background teardowns share it, inside the default 30s pod grace period.
const shutdownTimeout = 25 * time.Second

// appCheckTimeout bounds serve's startup check of the GitHub App
// credentials (newGitHub).
const appCheckTimeout = 30 * time.Second

func main() {
	if err := rootCmd().Execute(); err != nil {
		os.Exit(exitCode(err))
	}
}

// rootCmd builds the badil command and its subcommands.
func rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:          "badil",
		Short:        "Preview environment manager",
		Version:      buildVersion(),
		SilenceUsage: true,
	}

	root.AddCommand(serveCmd())
	root.AddCommand(listCmd())
	root.AddCommand(waitCmd())
	root.AddCommand(versionCmd())
	return root
}

func serveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Start the HTTP server",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg, err := config.Load()
			if err != nil {
				return fmt.Errorf("loading config: %w", err)
			}

			interval, ttl, err := config.LoadSweepSchedule()
			if err != nil {
				return err
			}

			var m *metrics.Metrics
			if cfg.MetricsAddr != "" {
				m = metrics.New()
			}

			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			p, err := newProvider(ctx, cfg)
			if err != nil {
				return err
			}

			previewStatus := statuskube.InCluster(ctx)
			expiry := expirykube.InCluster(ctx)
			namespaces := namespace.InCluster(ctx)
			if err = loadStatus(ctx, previewStatus); err != nil {
				return err
			}
			wake := app.NewWake()
			st, err := newStore(ctx, p, cfg,
				append(statusHooks(previewStatus, wake), store.WithMetrics(m))...)
			if err != nil {
				return err
			}
			defer closeStore(ctx, st)
			previewStatus.Start(ctx, st)

			a := app.New(app.Config{
				Store: st, Forge: p, Metrics: m, Namespaces: namespaces, Wake: wake, Status: previewStatus,
				Expiry: expiry,
			})
			srv := server.NewServer(a, p, p, cfg.DeployToken, serverOptions(p, cfg, m, ttl)...)
			catchUp := a.CatchUp()
			httpSrv := server.NewHTTPServer(cfg.ListenAddr, srv)

			if !srv.DeployAPI() {
				slog.InfoContext(ctx, "deploy API disabled",
					slog.String("reason", "BADIL_DEPLOY_TOKEN is unset and GITHUB_OIDC_DEPLOY is off"))
			}
			if m != nil {
				app.CountPreviews(ctx, st, m)
			}
			server.ServeInBackground(ctx, "server", httpSrv, os.Exit)
			var metricsSrv *http.Server
			if m != nil {
				metricsSrv = server.StartMetricsServer(ctx, cfg.MetricsAddr, m.Handler(), os.Exit)
			}
			a.Go(func() { app.RunCatchUp(ctx, catchUp) })
			a.StartSweepLoop(ctx, app.SweepAPI(st, p, m, expiry), catchUp, m, interval, ttl)

			<-ctx.Done()
			slog.InfoContext(ctx, "shutting down server")
			shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
			defer cancel()
			shutdownErr := server.ShutdownServers(shutdownCtx, httpSrv, metricsSrv)
			if shutdownErr == nil {
				shutdownErr = a.WaitBackground(shutdownCtx)
			}
			previewStatus.Close(shutdownCtx)
			return shutdownErr
		},
	}
}

// serverOptions returns the server's options: the metrics m, the status and
// read tokens of cfg, the sweep TTL ttl and, when the forge p has one, its
// caller identity.
func serverOptions(p forge.Provider, cfg *config.Config, m *metrics.Metrics, ttl time.Duration) []server.Option {
	opts := []server.Option{
		server.WithMetrics(m),
		server.WithStatusToken(cfg.StatusToken),
		server.WithReadToken(cfg.ReadToken), server.WithPreviewTTL(ttl),
	}
	if callers, ok := p.Callers(); ok {
		opts = append(opts, server.WithCallers(callers))
	}
	return opts
}

// newProvider builds the forge cfg.Forge selects. config.Load accepts only
// the forges it builds.
func newProvider(ctx context.Context, cfg *config.Config) (forge.Provider, error) {
	switch cfg.Forge {
	case forgegithub.Name:
		f, err := newGitHub(ctx)
		if err != nil {
			return nil, err
		}
		return f, nil
	default:
		return nil, fmt.Errorf("FORGE %q has no provider", cfg.Forge)
	}
}

// newGitHub builds the GitHub forge from the GITHUB_* settings
// (forgegithub.LoadSettings, forgegithub.NewFromSettings), then checks its
// App's credentials and installation (forgegithub.Forge.Check) within
// appCheckTimeout.
func newGitHub(ctx context.Context) (*forgegithub.Forge, error) {
	s, err := forgegithub.LoadSettings()
	if err != nil {
		return nil, fmt.Errorf("loading config: %w", err)
	}
	f, err := forgegithub.NewFromSettings(s)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, appCheckTimeout)
	defer cancel()
	if err = f.Check(ctx); err != nil {
		return nil, fmt.Errorf("github app check: %w", err)
	}
	return f, nil
}

// loadStatus reads the previews' status back into s (status.Store.Load),
// before the server listens. A failed read is returned.
func loadStatus(ctx context.Context, s *status.Store) error {
	if err := s.Load(ctx); err != nil {
		return fmt.Errorf("loading preview status: %w", err)
	}
	return nil
}

// statusHooks returns the store options that keep s in step with the gitops
// repo: the status of the previews a landed push deleted is deleted, and
// every fetch that moves the head collects the status of the previews no
// longer there. Both wake the waits through wake.
func statusHooks(s *status.Store, wake *app.Wake) []store.Option {
	return []store.Option{
		store.WithApplied(app.AppliedHook(s, wake)),
		store.WithHeadMoved(app.HeadMovedHook(s, wake)),
	}
}

// newStore builds the gitops repo store. It commits as commitIdentity's
// identity, signed with cfg.GitOpsSigningKey when set, clones the gitops repo
// cfg.GitOpsRepoURL into cfg.GitOpsCloneDir with the credentials of
// gitopsCredentials and is configured by opts; an identity that can't be
// resolved or a failed clone is an error.
func newStore(
	ctx context.Context, p forge.Provider, cfg *config.Config, opts ...store.Option,
) (*store.GitStore, error) {
	identity, err := commitIdentity(ctx, p, cfg)
	if err != nil {
		return nil, err
	}
	return store.Open(ctx, store.CloneConfig{
		URL:         cfg.GitOpsRepoURL,
		Dir:         cfg.GitOpsCloneDir,
		Credentials: gitopsCredentials(cfg.GitOpsRepoUsername, p.GitUsername(), cfg.GitOpsRepoToken),
	}, identity, append(opts, store.WithSigningKey(cfg.GitOpsSigningKey))...)
}

// commitIdentity returns the gitops commit identity: cfg.GitOpsCommitName
// and cfg.GitOpsCommitEmail when set, else badil's identity on the forge
// (forge.Provider.CommitIdentity).
func commitIdentity(ctx context.Context, p forge.Provider, cfg *config.Config) (store.CommitIdentity, error) {
	if cfg.GitOpsCommitName != "" {
		return store.CommitIdentity{Name: cfg.GitOpsCommitName, Email: cfg.GitOpsCommitEmail}, nil
	}
	name, email, err := p.CommitIdentity(ctx)
	if err != nil {
		return store.CommitIdentity{}, fmt.Errorf("gitops commit identity: %w", err)
	}
	return store.CommitIdentity{Name: name, Email: email}, nil
}

// gitopsCredentials authenticates the store's git calls with token
// (GITOPS_REPO_TOKEN), as username (GITOPS_REPO_USERNAME) or, when it is
// empty, defaultUsername, the forge's (forge.Provider.GitUsername).
func gitopsCredentials(username, defaultUsername, token string) func(context.Context) (string, string, error) {
	user := cmp.Or(username, defaultUsername)
	return func(context.Context) (string, string, error) {
		return user, token, nil
	}
}

// closeStore removes the store's clone directory when it made one, logging a
// failure.
func closeStore(ctx context.Context, st *store.GitStore) {
	if err := st.Close(); err != nil {
		slog.Default().WarnContext(ctx, "removing the gitops clone failed", slog.String("err", err.Error()))
	}
}
