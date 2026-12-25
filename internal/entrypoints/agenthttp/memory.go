package agenthttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/juex-ai/juex/internal/features/memory"
)

type memoryDocument struct {
	memory.Entry
	Revision string `json:"revision"`
}

func (s *Server) handleMemory(w http.ResponseWriter, r *http.Request) {
	if !s.opts.Cfg.ModuleEnabled(memory.ModuleID) {
		writeErr(w, http.StatusNotFound, "module_disabled", "Memory is disabled for this Agent")
		return
	}
	store := memory.NewStore(s.opts.Cfg.RuntimePaths().StateDir)
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		entries, err := store.Search(r.Context(), r.URL.Query().Get("q"))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "memory_read_failed", err.Error())
			return
		}
		documents := make([]memoryDocument, 0, len(entries))
		for _, e := range entries {
			documents = append(documents, memoryDocument{e, e.Revision()})
		}
		writeJSON(w, http.StatusOK, documents)
		return
	case http.MethodPut, http.MethodDelete:
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET, PUT or DELETE required")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "invalid_request", "Cannot read memory request within 256 KiB")
		return
	}
	var doc memoryDocument
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if !utf8.Valid(data) || dec.Decode(&doc) != nil || dec.Decode(new(any)) != io.EOF || doc.Name == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "Expected a UTF-8 memory document with a name")
		return
	}
	if r.Method == http.MethodDelete {
		err = store.DeleteIfRevision(r.Context(), doc.Name, doc.Revision)
	} else {
		if len(doc.Body) > 32<<10 {
			writeErr(w, http.StatusRequestEntityTooLarge, "body_too_large", "Memory body exceeds 32 KiB")
			return
		}
		doc.Entry, err = store.WriteIfRevision(r.Context(), doc.Entry, doc.Revision)
	}
	if errors.Is(err, memory.ErrConflict) {
		writeErr(w, http.StatusConflict, "conflict", err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "memory_update_failed", err.Error())
		return
	}
	if r.Method == http.MethodDelete {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	doc.Revision = doc.Entry.Revision()
	writeJSON(w, http.StatusOK, doc)
}
