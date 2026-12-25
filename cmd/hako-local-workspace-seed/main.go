//go:build linux

// hako-local-workspace-seed applies the checked-in development Tenant and
// local Resource Plane seed to a local PostgreSQL database.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/mo3789530/hako/internal/store/dsql"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "local Workspace database seed failed: %v (failure_class=local_seed)\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	if ctx == nil {
		return errors.New("seed context is required")
	}
	databaseURL := strings.TrimSpace(os.Getenv("HAKO_DATABASE_URL"))
	if databaseURL == "" || strings.TrimSpace(os.Getenv("HAKO_DSQL_HOST")) != "" {
		return errors.New("local Workspace seed requires HAKO_DATABASE_URL")
	}
	seedSQL, err := os.ReadFile("scripts/seed-local-workspace.sql")
	if err != nil || len(seedSQL) == 0 || len(seedSQL) > 64<<10 {
		return errors.New("read local Workspace seed SQL")
	}
	pool, err := dsql.OpenPostgres(ctx, databaseURL)
	if err != nil {
		return errors.New("connect local Workspace seed database")
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, string(seedSQL)); err != nil {
		return errors.New("apply local Workspace seed SQL")
	}
	selectedPlane := strings.TrimSpace(os.Getenv("HAKO_LOCAL_RESOURCE_PLANE_ID"))
	if selectedPlane != "" {
		if selectedPlane != "rp-local" && selectedPlane != "rp-local-podman" {
			return errors.New("local Workspace seed Resource Plane is invalid")
		}
		var otherLocalWorkspaces bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM placements p
			JOIN workspace_status s ON s.workspace_id = p.workspace_id
			WHERE p.resource_plane_id IN ('rp-local', 'rp-local-podman')
			  AND p.resource_plane_id <> $1 AND s.observed_state <> 'deleted'
		)`, selectedPlane).Scan(&otherLocalWorkspaces); err != nil {
			return errors.New("check Workspaces on the other local Resource Plane")
		}
		if otherLocalWorkspaces {
			return errors.New("non-deleted Workspaces exist on the other local Resource Plane")
		}
	}
	return nil
}
