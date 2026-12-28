package main

import (
	"database/sql"
	"errors"
)

// Source provenance is separate from the user-maintained customer group. IDs
// stay strings, so large QQ identifiers and groups with the same name do not
// collapse into one target. Counts describe retained local profiles only.
type sourceQQGroup struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func validSourceQQGroupID(id string) bool { return id == "" || validQQRosterID(id) }

// Both JSON levels are guarded: a damaged profile or a primitive array element
// must not cause json_extract to fail or broaden a selected cohort.
func sourceQQGroupArray(column string) string {
	return "CASE WHEN json_valid(" + column + ") THEN CASE WHEN json_type(" + column + ")='array' THEN " + column + " ELSE '[]' END ELSE '[]' END"
}

const sourceQQGroupObject = "CASE WHEN source_group.type='object' THEN source_group.value ELSE '{}' END"

func sourceQQGroupMembership(column string) string {
	return "EXISTS(SELECT 1 FROM json_each(" + sourceQQGroupArray(column) + ") source_group WHERE json_type(" + sourceQQGroupObject + ",'$.id')='text' AND json_extract(" + sourceQQGroupObject + ",'$.id')=?)"
}

func readSourceQQGroups(db storeReader) ([]sourceQQGroup, error) {
	obj := sourceQQGroupObject
	rows, err := db.Query(`WITH sources AS (
 SELECT p.customer_id,p.last_seen,json_extract(` + obj + `,'$.id') AS source_id,
 CASE WHEN json_type(` + obj + `,'$.name')='text' AND length(CAST(json_extract(` + obj + `,'$.name') AS BLOB))<=4096
 THEN json_extract(` + obj + `,'$.name') ELSE '' END AS source_name
 FROM qq_customer_profiles p JOIN customers c ON c.id=p.customer_id,
 json_each(` + sourceQQGroupArray("p.source_groups") + `) source_group
 WHERE json_type(` + obj + `,'$.id')='text'),
 ranked AS (SELECT *,row_number() OVER(PARTITION BY source_id ORDER BY (trim(source_name)<>'') DESC,last_seen DESC,customer_id DESC,source_name) AS choice FROM sources),
 counts AS (SELECT source_id,count(DISTINCT customer_id) AS total FROM sources GROUP BY source_id)
 SELECT r.source_id,r.source_name,c.total FROM ranked r JOIN counts c USING(source_id) WHERE r.choice=1
 ORDER BY lower(r.source_name),length(r.source_id),r.source_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []sourceQQGroup{}
	for rows.Next() {
		var group sourceQQGroup
		if err = rows.Scan(&group.ID, &group.Name, &group.Count); err != nil {
			return nil, err
		}
		if validQQRosterID(group.ID) {
			groups = append(groups, group)
		}
	}
	return groups, rows.Err()
}

// The name is a task-creation snapshot, never resolved again on task display or
// execution. A later source rename or removal cannot retarget an existing task.
func writeTaskSourceQQGroup(tx *sql.Tx, taskID int64, sourceID string) error {
	if sourceID == "" {
		return nil
	}
	groups, err := readSourceQQGroups(tx)
	if err != nil {
		return err
	}
	for _, group := range groups {
		if group.ID == sourceID {
			_, err = tx.Exec("INSERT INTO task_source_groups(task_id,source_qq_group_id,source_qq_group_name) VALUES(?,?,?)", taskID, group.ID, group.Name)
			return err
		}
	}
	return errors.New("所选来源QQ群已不存在，请刷新客户范围后重试")
}
