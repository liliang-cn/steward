package agents

import (
	"path/filepath"
	"strings"

	"github.com/liliang-cn/steward/internal/config"
)

// resolveExecutionDBPath chooses the SQLite path for the CortexDB execution
// graph. An explicit ExecutionDBPath wins; otherwise execution.db sits beside
// DBPath (or stays in-memory when DBPath is empty or ":memory:").
func resolveExecutionDBPath(cfg config.Config) string {
	if p := strings.TrimSpace(cfg.ExecutionDBPath); p != "" {
		return p
	}
	dbPath := strings.TrimSpace(cfg.DBPath)
	if dbPath == "" || dbPath == ":memory:" {
		return ":memory:"
	}
	return filepath.Join(filepath.Dir(dbPath), "execution.db")
}
