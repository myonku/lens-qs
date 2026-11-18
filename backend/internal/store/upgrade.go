package store

import (
	"context"
	"fmt"
	"github.com/jmoiron/sqlx"
)

// Upgrade is an explicit, fingerprint-bound, non-destructive upgrade from schema 7 through 10.
// No API startup path invokes it. All data and existing checksums are retained.
func Upgrade(ctx context.Context, db *sqlx.DB, driver, expected string) error {
	inv, e := Inspect(ctx, db, driver)
	if e != nil {
		return e
	}
	if expected == "" || inv.Fingerprint != expected {
		return fmt.Errorf("target fingerprint mismatch")
	}
	if inv.Version == LatestSchemaVersion {
		return CheckReady(ctx, db, driver)
	}
	if inv.Version < 7 || inv.Version >= LatestSchemaVersion {
		return fmt.Errorf("upgrade requires a known schema from v7 through v%d", LatestSchemaVersion-1)
	}
	_, e = migrate(ctx, db, driver, LatestSchemaVersion, true, inv.DataDigest)
	return e
}
