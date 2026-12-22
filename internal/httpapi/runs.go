package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"
)

func (s *Server) handleRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	execDB := s.store.ExecutionDB()
	if execDB == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "runs": []cortexdb.Run{}})
		return
	}
	q := cortexdb.RunQuery{
		Agent:  strings.TrimSpace(r.URL.Query().Get("agent")),
		Status: strings.TrimSpace(r.URL.Query().Get("status")),
		Limit:  50,
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			q.Limit = n
		}
	}
	runs, err := execDB.ListRuns(r.Context(), q)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if runs == nil {
		runs = []cortexdb.Run{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "runs": runs})
}

func (s *Server) handleRunsStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	execDB := s.store.ExecutionDB()
	if execDB == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	req := cortexdb.ExecutionCostStatsRequest{
		Agent:   strings.TrimSpace(r.URL.Query().Get("agent")),
		Kind:    strings.TrimSpace(r.URL.Query().Get("kind")),
		ModelID: strings.TrimSpace(r.URL.Query().Get("model_id")),
		Since:   strings.TrimSpace(r.URL.Query().Get("since")),
		Until:   strings.TrimSpace(r.URL.Query().Get("until")),
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			req.Limit = n
		}
	}
	stats, err := execDB.ExecutionCostStats(r.Context(), req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleRunDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	execDB := s.store.ExecutionDB()
	if execDB == nil {
		writeErr(w, http.StatusNotFound, "execution audit disabled")
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id query parameter required")
		return
	}
	run, err := execDB.GetRun(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	steps, err := execDB.RunSteps(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run, "steps": steps})
}
