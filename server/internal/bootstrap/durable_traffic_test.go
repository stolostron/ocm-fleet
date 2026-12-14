//go:build durableworktrace

package bootstrap

import (
	"database/sql"
	"regexp"

	"github.com/jackc/pgx/v5/pgproto3"
)

var writeSQL = regexp.MustCompile(`(?i)\b(insert\s+into|update\s+\S+\s+set|delete\s+from)\b`)

func init() {
	sql.FleetSQLProbe = func(kind, statement string) {
		switch kind {
		case "begin":
			measuredDB.begins.Add(1)
		case "commit":
			measuredDB.commits.Add(1)
		case "rollback":
			measuredDB.rollbacks.Add(1)
		case "statement":
			measuredDB.statements.Add(1)
			if writeSQL.MatchString(statement) {
				measuredDB.writes.Add(1)
			}
		}
	}
	pgproto3.FleetFlushProbe = func() { measuredDB.postgresFlushes.Add(1) }
}
