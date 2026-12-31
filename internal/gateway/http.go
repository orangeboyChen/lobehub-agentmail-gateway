package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"

	"gorm.io/gorm"
)

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, code string) {
	write(w, status, object{"error": object{"code": code, "message": code}})
}

type object = map[string]any

func id(prefix string) string { return prefix + rand.Text() }
func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func missing(w http.ResponseWriter, err error) bool {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(w, 404, "not_found")
	} else if err != nil {
		fail(w, 500, "storage_error")
	}
	return err != nil
}
