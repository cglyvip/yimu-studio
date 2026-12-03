package http

import (
	"context"
	"errors"
	nethttp "net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/imagehost"
)

// ImageHostProber is implemented by imagehost.Publisher. It is intentionally
// narrow so settings tests can inject a local HTTP client without touching the
// generation service.
type ImageHostProber interface {
	Probe(context.Context, imagehost.Config) imagehost.ProbeResult
}

func init() { settingsRouteRegistrars = append(settingsRouteRegistrars, registerImageHostSettings) }

func registerImageHostSettings(r chi.Router, d SettingsCenterDeps) {
	if d.Settings == nil {
		return
	}
	h := &imageHostHandler{d: d}
	r.Get("/image-host", h.get)
	r.Put("/image-host", h.put)
	r.Post("/image-host/test", h.test)
}

type imageHostHandler struct{ d SettingsCenterDeps }

type imageHostView struct {
	Enabled    bool   `json:"enabled"`
	Endpoint   string `json:"endpoint"`
	HasAPIKey  bool   `json:"hasApiKey"`
	Expiration string `json:"expiration"`
}

type imageHostInput struct {
	Enabled    bool   `json:"enabled"`
	Endpoint   string `json:"endpoint"`
	APIKey     string `json:"apiKey"`
	Expiration string `json:"expiration"`
}

func (h *imageHostHandler) load() (imagehost.Config, bool, error) {
	return imagehost.Load(h.d.Settings)
}

func imageHostViewOf(c imagehost.Config, configured bool) imageHostView {
	return imageHostView{Enabled: c.Enabled, Endpoint: c.Endpoint, HasAPIKey: configured && c.APIKey != "", Expiration: c.Expiration}
}

func (h *imageHostHandler) get(w nethttp.ResponseWriter, _ *nethttp.Request) {
	c, ok, err := h.load()
	if err != nil {
		scWriteError(w, err)
		return
	}
	writeJSON(w, nethttp.StatusOK, imageHostViewOf(c, ok))
}

func (h *imageHostHandler) decode(w nethttp.ResponseWriter, r *nethttp.Request) (imagehost.Config, error) {
	var in imageHostInput
	if err := scDecodeStrict(w, r, &in); err != nil {
		return imagehost.Config{}, err
	}
	c := imagehost.Config{Enabled: in.Enabled, Endpoint: strings.TrimSpace(in.Endpoint), APIKey: strings.TrimSpace(in.APIKey), Expiration: strings.TrimSpace(in.Expiration)}
	if c.APIKey == "" {
		if saved, ok, err := h.load(); err != nil {
			return c, err
		} else if ok {
			// A blank key preserves the saved secret only when the endpoint is unchanged.
			if c.Endpoint == "" || c.Endpoint == saved.Endpoint {
				c.APIKey = saved.APIKey
			}
		}
	}
	return c, nil
}

func imageHostValidation(err error) error {
	var fe *imagehost.FieldError
	if errors.As(err, &fe) {
		return scValidation(fe.Field, fe.Msg)
	}
	return err
}

func (h *imageHostHandler) put(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, err := h.decode(w, r)
	if err != nil {
		scWriteError(w, imageHostValidation(err))
		return
	}
	if err := imagehost.Save(h.d.Settings, c); err != nil {
		scWriteError(w, imageHostValidation(err))
		return
	}
	saved, ok, err := h.load()
	if err != nil {
		scWriteError(w, err)
		return
	}
	writeJSON(w, nethttp.StatusOK, imageHostViewOf(saved, ok))
}

func (h *imageHostHandler) test(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, err := h.decode(w, r)
	if err != nil {
		scWriteError(w, imageHostValidation(err))
		return
	}
	p := imagehost.NewPublisher(h.d.Settings, nil, nil)
	writeJSON(w, nethttp.StatusOK, p.Probe(r.Context(), c))
}
