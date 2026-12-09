package api

import (
	"net/http"
	"strings"

	"gmailmanager/internal/provider"
)

// noteLimit bounds a note so a pasted blob cannot bloat the table.
const noteLimit = 500

type bulkNoteReq struct {
	// IDs selects the accounts. Empty means every account of Provider, or the
	// whole pool when Provider is empty as well.
	IDs      []int64 `json:"ids"`
	Provider string  `json:"provider"`
	// Note is the text to write. An empty string clears the note.
	Note string `json:"note"`
}

// POST /api/accounts/notes — batch note (备注) assignment.
func (s *Server) handleBulkNotes(w http.ResponseWriter, r *http.Request) {
	var req bulkNoteReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	note := strings.TrimSpace(req.Note)
	if len([]rune(note)) > noteLimit {
		writeErr(w, http.StatusBadRequest, "备注过长（最多 500 字）")
		return
	}
	if req.Provider != "" && !provider.Valid(provider.Key(req.Provider)) {
		writeErr(w, http.StatusBadRequest, "不支持的邮箱服务商")
		return
	}
	if len(req.IDs) > 2000 {
		writeErr(w, http.StatusBadRequest, "单次最多处理 2000 个账号")
		return
	}

	var (
		n   int64
		err error
	)
	switch {
	case len(req.IDs) > 0:
		n, err = s.store.SetNotes(r.Context(), req.IDs, note)
	case req.Provider != "":
		n, err = s.store.SetNotesByProvider(r.Context(), req.Provider, note)
	default:
		// No selection and no provider would touch the whole pool; require an
		// explicit confirmation so a stray request cannot relabel everything.
		writeErr(w, http.StatusBadRequest, "请选择账号或指定服务商")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated": n})
}
