//go:build !solution

package filecache

import (
	"io"
	"net/http"

	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/build"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
)

type Handler struct {
	l     *zap.Logger
	cache *Cache
	g     singleflight.Group
}

func NewHandler(l *zap.Logger, cache *Cache) *Handler {
	return &Handler{l: l, cache: cache}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("/file", func(rw http.ResponseWriter, r *http.Request) {
		var id build.ID
		if err := id.UnmarshalText([]byte(r.URL.Query().Get("id"))); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}

		switch r.Method {
		case http.MethodGet:
			path, unlock, err := h.cache.Get(id)
			if err != nil {
				http.Error(rw, err.Error(), http.StatusNotFound)
				return
			}
			defer unlock()

			http.ServeFile(rw, r, path)
		case http.MethodPut:
			_, err, _ := h.g.Do(id.String(), func() (interface{}, error) {
				_, unlock, err := h.cache.Get(id)
				switch err {
				case nil:
					unlock()
					return nil, nil
				case ErrNotFound:
				default:
					return nil, err
				}

				w, abort, err := h.cache.Write(id)
				if err != nil {
					if err == ErrExists {
						return nil, nil
					}

					return nil, err
				}

				if _, err := io.Copy(w, r.Body); err != nil {
					_ = abort()
					return nil, err
				}

				closeErr := w.Close()
				if closeErr != nil {
					_ = abort()
					return nil, closeErr
				}

				return nil, nil
			})
			if err != nil {
				http.Error(rw, err.Error(), http.StatusInternalServerError)
				return
			}
		default:
			http.Error(rw, "bad method", http.StatusMethodNotAllowed)
		}
	})
}
