package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/media"
)

func callerOwner(ctx context.Context, extra *mcp.RequestExtra, cfg config.Config) string {
	if extra != nil && extra.TokenInfo != nil && extra.TokenInfo.UserID != "" {
		return extra.TokenInfo.UserID
	}
	if info := sdkauth.TokenInfoFromContext(ctx); info != nil && info.UserID != "" {
		return info.UserID
	}
	if strings.TrimSpace(cfg.ServerToken) != "" {
		return "static"
	}
	return "local"
}

func newMediaHTTPMux(svc *decide.Service) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /_/media", handleMediaUpload(svc))
	mux.HandleFunc("DELETE /_/media/{id}", handleMediaDelete(svc))
	return mux
}

func handleMediaUpload(svc *decide.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		maxBytes := svc.Cfg.MaxMediaBytes
		if maxBytes <= 0 {
			maxBytes = config.DefaultMaxMediaBytes
		}
		// Allow modest multipart envelope overhead above the decoded payload limit.
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes+64*1024)

		reader, err := extractUploadReader(r)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeMediaError(w, err)
				return
			}
			writeJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}

		owner := callerOwner(r.Context(), nil, svc.Cfg)
		rec, err := svc.Loader.Uploads.Put(r.Context(), owner, reader, maxBytes)
		if err != nil {
			writeMediaError(w, err)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(rec)
	}
}

func extractUploadReader(r *http.Request) (io.Reader, error) {
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	if strings.HasPrefix(strings.ToLower(ct), "multipart/form-data") {
		mr, err := r.MultipartReader()
		if err != nil {
			return nil, errors.New("invalid multipart form upload")
		}
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("malformed multipart upload stream: %w", err)
			}
			if part.FormName() == "file" {
				return part, nil
			}
		}
		return nil, errors.New("multipart upload missing 'file' form field")
	}
	return r.Body, nil
}

func handleMediaDelete(svc *decide.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		owner := callerOwner(r.Context(), nil, svc.Cfg)
		if err := svc.Loader.Uploads.Delete(id, owner); err != nil {
			if errors.Is(err, media.ErrUploadNotFound) {
				writeJSONError(w, http.StatusNotFound, "not_found", "uploaded media handle not found")
				return
			}
			writeJSONError(w, http.StatusInternalServerError, "media_error", "failed to delete media handle")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func writeMediaError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	switch {
	case errors.As(err, &maxErr), errors.Is(err, media.ErrUploadTooLarge):
		writeJSONError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "uploaded media exceeds max_media_bytes")
	case errors.Is(err, media.ErrUploadEmpty):
		writeJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, media.ErrUploadUnsupportedType), errors.Is(err, media.ErrUploadDisallowedModality):
		writeJSONError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", err.Error())
	case errors.Is(err, media.ErrUploadQuotaCount):
		writeJSONError(w, http.StatusTooManyRequests, "quota_exceeded", err.Error())
	case errors.Is(err, media.ErrUploadQuotaBytes):
		writeJSONError(w, http.StatusInsufficientStorage, "quota_exceeded", err.Error())
	default:
		writeJSONError(w, http.StatusInternalServerError, "media_error", "failed to store uploaded media")
	}
}

func writeJSONError(w http.ResponseWriter, status int, errType, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
		},
	})
}
