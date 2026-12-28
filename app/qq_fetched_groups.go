package main

import (
	"context"
	"database/sql"
)

type qqFetchedGroupInfo struct {
	FetchedAt  string
	SavedCount int
}

func initQQFetchedGroups(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS qq_fetched_groups(
 group_id TEXT PRIMARY KEY,
 group_name TEXT NOT NULL DEFAULT '',
 member_count INTEGER NOT NULL DEFAULT 0,
 saved_count INTEGER NOT NULL DEFAULT 0,
 last_fetched TEXT NOT NULL);`)
	return err
}

// recordFetchedQQGroupsTx persists every group successfully pulled and saved
// within the same SQLite transaction as the customer rows. Rolled-back or
// failed runs never mark a group as fetched.
func recordFetchedQQGroupsTx(ctx context.Context, tx *sql.Tx, s *qqRosterSnapshot, now string) error {
	if s == nil || len(s.Groups) == 0 {
		return nil
	}
	counts := make(map[string]int, len(s.Groups))
	for _, p := range s.People {
		if len(p.Groups) > 0 {
			seen := make(map[string]bool, len(p.Groups))
			for _, g := range p.Groups {
				if g.ID != "" && !seen[g.ID] {
					seen[g.ID] = true
					counts[g.ID]++
				}
			}
		} else if p.SourceGroupID != "" {
			counts[p.SourceGroupID]++
		}
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO qq_fetched_groups(group_id,group_name,member_count,saved_count,last_fetched)
 VALUES(?,?,?,?,?)
 ON CONFLICT(group_id) DO UPDATE SET
 group_name=excluded.group_name,
 member_count=excluded.member_count,
 saved_count=excluded.saved_count,
 last_fetched=excluded.last_fetched`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, g := range s.Groups {
		if !validQQRosterID(g.GroupID) {
			continue
		}
		if _, err = stmt.ExecContext(ctx, g.GroupID, g.Name, g.MemberCount, counts[g.GroupID], now); err != nil {
			return err
		}
	}
	return nil
}

// annotateFetchedQQGroups marks groups that have already been pulled & saved
// (from qq_fetched_groups AND existing customer provenance in qq_customer_profiles),
// so previously imported groups are immediately recognized after upgrading.
func annotateFetchedQQGroups(db *sql.DB, groups []qqRosterGroup) []qqRosterGroup {
	out := append([]qqRosterGroup{}, groups...)
	if db == nil || len(out) == 0 {
		return out
	}
	fetched := map[string]qqFetchedGroupInfo{}

	if rows, err := db.Query("SELECT group_id, saved_count, last_fetched FROM qq_fetched_groups"); err == nil {
		for rows.Next() {
			var id, at string
			var saved int
			if rows.Scan(&id, &saved, &at) == nil && validQQRosterID(id) {
				fetched[id] = qqFetchedGroupInfo{FetchedAt: at, SavedCount: saved}
			}
		}
		rows.Close()
	}

	if sources, err := readSourceQQGroups(db); err == nil {
		for _, src := range sources {
			info := fetched[src.ID]
			if src.Count > 0 {
				info.SavedCount = src.Count
			}
			fetched[src.ID] = info
		}
	}

	for i := range out {
		if info, ok := fetched[out[i].GroupID]; ok {
			out[i].Fetched = true
			out[i].FetchedAt = info.FetchedAt
			out[i].SavedCount = info.SavedCount
		}
	}
	return out
}
