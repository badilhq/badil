package github

import (
	"context"
	"fmt"
)

// Check checks the credentials of the forge's App and its installation:
// GET /app with the App JWT, then an installation token for the
// installation. The first failure is returned with the GitHub error.
func (f *Forge) Check(ctx context.Context) error {
	if _, _, err := f.app.Client(f.app.AppsTransport()).Apps.Get(ctx, ""); err != nil {
		return fmt.Errorf("GET /app: %w", err)
	}
	if _, err := f.app.InstallationTransport(f.installationID).Token(ctx); err != nil {
		return fmt.Errorf("installation %d token: %w", f.installationID, err)
	}
	return nil
}
