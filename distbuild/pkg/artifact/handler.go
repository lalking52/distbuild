//go:build !solution

package artifact

import (
	"net/http"

	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/build"
	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/tarstream"
	"go.uber.org/zap"
)

type Handler struct {
	l *zap.Logger
	c *Cache
}

func NewHandler(l *zap.Logger, c *Cache) *Handler {
	return &Handler{l: l, c: c}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("/artifact", func(rw http.ResponseWriter, r *http.Request) {
		var id build.ID
		if err := id.UnmarshalText([]byte(r.URL.Query().Get("id"))); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}

		dir, unlock, err := h.c.Get(id)
		if err != nil {
			http.Error(rw, err.Error(), http.StatusNotFound)
			return
		}
		defer unlock()

		if err := tarstream.Send(dir, rw); err != nil {
			h.l.Error("artifact send failed", zap.Error(err))
		}
	})
}
