//go:build !solution

package api

import (
	"encoding/json"
	"net/http"

	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/build"
	"go.uber.org/zap"
)

type BuildHandler struct {
	l *zap.Logger
	s Service
}

func NewBuildService(l *zap.Logger, s Service) *BuildHandler {
	return &BuildHandler{l: l, s: s}
}

type statusWriter struct {
	w     http.ResponseWriter
	enc   *json.Encoder
	ctrl  *http.ResponseController
	wrote bool
}

func (w *statusWriter) Started(rsp *BuildStarted) error {
	w.wrote = true
	if err := w.enc.Encode(rsp); err != nil {
		return err
	}

	return w.ctrl.Flush()
}

func (w *statusWriter) Updated(update *StatusUpdate) error {
	if err := w.enc.Encode(update); err != nil {
		return err
	}

	return w.ctrl.Flush()
}

func (h *BuildHandler) Register(mux *http.ServeMux) {
	mux.HandleFunc("/build", func(rw http.ResponseWriter, r *http.Request) {
		var req BuildRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}

		ctrl := http.NewResponseController(rw)
		rw.Header().Set("Content-Type", "application/json")
		w := &statusWriter{w: rw, enc: json.NewEncoder(rw), ctrl: ctrl}

		err := h.s.StartBuild(r.Context(), &req, w)
		if err != nil {
			h.l.Error("start build failed", zap.Error(err))

			if w.wrote {
				_ = w.Updated(&StatusUpdate{BuildFailed: &BuildFailed{Error: err.Error()}})
			} else {
				http.Error(rw, err.Error(), http.StatusInternalServerError)
			}
		}
	})

	mux.HandleFunc("/signal", func(rw http.ResponseWriter, r *http.Request) {
		var id build.ID
		if err := id.UnmarshalText([]byte(r.URL.Query().Get("build_id"))); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}

		var req SignalRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}

		resp, err := h.s.SignalBuild(r.Context(), id, &req)
		if err != nil {
			h.l.Error("signal failed", zap.Error(err))
			http.Error(rw, err.Error(), http.StatusInternalServerError)

			return
		}

		_ = json.NewEncoder(rw).Encode(resp)
	})
}
