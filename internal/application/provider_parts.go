package application

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/providers"
	"masamong/internal/providers/decode"
	"masamong/internal/providers/kma"
)

// dataHosts is where a person makes the key of a data service; the model hosts and the web services name their own.
var dataHosts = []map[string]string{
	{"kind": config.KindKMA, "key_url": "https://apihub.kma.go.kr"},
	{"kind": config.KindFinnhub, "key_url": "https://finnhub.io/dashboard"},
	{"kind": config.KindFX, "key_url": "https://app.exchangerate-api.com/sign-up"},
}

// probePart is one of the services behind a key. The owner of a KMA or a Kakao key switches each of them on at the host;
// until then the host refuses the key there with 403, and only there.
type probePart struct {
	name string // provider.part.<kind>.<name>; "" is a service that every key opens
	ask  func(ctx context.Context) error
}

// probeParts asks every part, each within limit, and returns those that are not switched on yet. The caller has
// reserved the quota unit of the first one.
func (r *Registry) probeParts(ctx context.Context, id string, limit time.Duration, parts ...probePart) (off []string, err error) {
	ask := func(p probePart) error {
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		return p.ask(ctx)
	}
	for i, part := range parts {
		if i > 0 {
			if err := r.reserve(id); err != nil {
				return nil, err
			}
		}
		err := ask(part)
		var refused *providers.Error
		if part.name != "" && errors.As(err, &refused) && refused.Status == http.StatusForbidden {
			off = append(off, part.name)
		} else if err != nil {
			return nil, err
		}
	}
	return off, nil
}

func (r *Registry) kmaParts(out map[string]any) []probePart {
	return []probePart{
		{"weather", func(ctx context.Context) error {
			region, err := kma.LookupGrid(kma.DefaultRegion)
			if err == nil {
				_, err = r.KMA.Current(ctx, region)
			}
			if errors.Is(err, decode.ErrKMANoData) { // nothing measured yet for this hour, but the key was taken
				return nil
			}
			return err
		}},
		{"warnings", func(ctx context.Context) error {
			found, err := r.KMA.ActiveWarnings(ctx)
			out["active_warnings"] = len(found)
			return err
		}},
		{"earthquakes", func(ctx context.Context) error {
			_, err := r.KMA.Earthquakes(ctx, 1)
			return err
		}},
	}
}

// partsOff is what a person does about the services of a key that are not switched on.
func (s *Service) partsOff(req action.Request, kind string, off []string) string {
	names := make([]string, len(off))
	for i, part := range off {
		names[i] = s.msg(req, "provider.part."+kind+"."+part)
	}
	return s.msg(req, "provider.off."+kind, "parts", strings.Join(names, ", "))
}
