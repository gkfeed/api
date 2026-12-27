package handlers

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"gkfeed/api/internal/auth"
	"net/http"
	"slices"
	"strings"
	"time"
)

type MCPKeys struct{ DB *sql.DB }
type permissions struct {
	Read   bool `json:"read"`
	Write  bool `json:"write"`
	Delete bool `json:"delete"`
}
type keyInfo struct {
	permissions
	ID      string     `json:"id"`
	Name    string     `json:"name"`
	Expires *time.Time `json:"expiresAt"`
	Used    *time.Time `json:"lastUsedAt"`
}

func digestKey(secret string) string { return hex.EncodeToString(auth.DigestToken(secret)) }

func (k MCPKeys) Manage(w http.ResponseWriter, r *http.Request) {
	user, ok := authenticatedUser(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if r.Method == "GET" {
		rows, err := k.DB.QueryContext(ctx, "SELECT id,name,can_read,can_write,can_delete,expires_at,last_used_at FROM mcp_keys WHERE user_id=$1 ORDER BY name,id", user.ID)
		if err != nil {
			writeInternalServerError(w, err)
			return
		}
		defer rows.Close()
		keys := []keyInfo{}
		for rows.Next() {
			var key keyInfo
			if err := rows.Scan(&key.ID, &key.Name, &key.Read, &key.Write, &key.Delete, &key.Expires, &key.Used); err != nil {
				writeInternalServerError(w, err)
				return
			}
			keys = append(keys, key)
		}
		if err := rows.Err(); err != nil {
			writeInternalServerError(w, err)
			return
		}
		writeJSON(w, keys)
		return
	}
	var input struct {
		permissions
		Name string
		Days int
	}
	if r.Method != "DELETE" {
		if !decodeJSON(w, r, &input) {
			return
		}
		if !input.Read && !input.Write && !input.Delete {
			http.Error(w, "Choose a permission", 400)
			return
		}
	}
	if r.Method == "POST" {
		name := strings.TrimSpace(input.Name)
		if name == "" || len([]rune(name)) > 80 || !slices.Contains([]int{0, 7, 30, 90}, input.Days) {
			http.Error(w, "Invalid name or lifetime", 400)
			return
		}
		var expiry *time.Time
		if input.Days > 0 {
			t := time.Now().UTC().AddDate(0, 0, input.Days)
			expiry = &t
		}
		var b [32]byte
		rand.Read(b[:])
		secret := "gkf_mcp_" + hex.EncodeToString(b[:])
		_, err := k.DB.ExecContext(ctx, "INSERT INTO mcp_keys(id,user_id,name,digest,can_read,can_write,can_delete,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)", uuid.New(), user.ID, name, digestKey(secret), input.Read, input.Write, input.Delete, expiry)
		if err != nil {
			writeInternalServerError(w, err)
			return
		}
		writeJSON(w, map[string]string{"secret": secret})
		return
	}
	id, err := uuid.Parse(mux.Vars(r)["key"])
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var res sql.Result
	if r.Method == "DELETE" {
		res, err = k.DB.ExecContext(ctx, "DELETE FROM mcp_keys WHERE id=$1 AND user_id=$2", id, user.ID)
	} else {
		res, err = k.DB.ExecContext(ctx, "UPDATE mcp_keys SET can_read=$3,can_write=$4,can_delete=$5 WHERE id=$1 AND user_id=$2", id, user.ID, input.Read, input.Write, input.Delete)
	}
	if err != nil {
		writeInternalServerError(w, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(204)
}

// Stateless requests always resolve current permissions, including for tools/call.
func (k MCPKeys) Endpoint(h *LibraryHandler, origins []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if origin := r.Header.Get("Origin"); origin != "" && !slices.Contains(origins, origin) {
			http.Error(w, "Forbidden", 403)
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		var user int
		var p permissions
		err := sql.ErrNoRows
		if ok && strings.HasPrefix(token, "gkf_mcp_") && len(token) == 72 {
			err = k.DB.QueryRowContext(r.Context(), "UPDATE mcp_keys SET last_used_at=now() WHERE digest=$1 AND (expires_at IS NULL OR expires_at>now()) RETURNING user_id,can_read,can_write,can_delete", digestKey(token)).Scan(&user, &p.Read, &p.Write, &p.Delete)
		}
		if err == sql.ErrNoRows {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Unauthorized", 401)
			return
		}
		if err != nil {
			writeInternalServerError(w, err)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)
		h.mcpHandler(user, p).ServeHTTP(w, r)
	})
}
