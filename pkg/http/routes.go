package httpx

import (
	"log/slog"
	"net/http"
	"slices"
	"sort"

	"github.com/truckmoov/services-go/pkg/identity"
)

type Audience string

const (
	Admin     Audience = "admin"
	Tenant    Audience = "tenant"
	Installer Audience = "installer"
	Service   Audience = "service"
	Public    Audience = "public"
)

type Refusal struct {
	Method   string
	Path     string
	IP       string
	Audience string
	Reason   string
}

// RefusalReporter must not block the request.
type RefusalReporter func(Refusal)

// Routes cannot register a route without saying who it serves, so nothing is reachable by omission.
type Routes struct {
	mux                *http.ServeMux
	enforce            bool
	enforcePermissions bool
	log                *slog.Logger
	report             RefusalReporter
	needs              map[string]Requirement
}

// NewRoutes only logs what it would refuse unless enforce is set.
func NewRoutes(mux *http.ServeMux, enforce bool, log *slog.Logger, report RefusalReporter) *Routes {
	mux.HandleFunc("/", NotFound)
	return &Routes{mux: mux, enforce: enforce, log: log, report: report, needs: map[string]Requirement{}}
}

func (r *Routes) EnforcePermissions(on bool) *Routes {
	r.enforcePermissions = on
	return r
}

// Handle panics at start-up on a route with no audience, or a user route with no permission.
func (r *Routes) Handle(pattern string, audiences []Audience, need Requirement, handler http.Handler) {
	if len(audiences) == 0 {
		panic("route " + pattern + " declares no audience")
	}
	if servesUsers(audiences) && !need.declared() {
		panic("route " + pattern + " declares no permission")
	}
	r.needs[pattern] = need
	r.mux.Handle(pattern, r.guard(audiences, need, handler))
}

func (r *Routes) HandleFunc(pattern string, audiences []Audience, need Requirement, handler http.HandlerFunc) {
	r.Handle(pattern, audiences, need, handler)
}

// Permissions lets tests check every route permission is one some role can hold.
func (r *Routes) Permissions() []string {
	var all []string
	for _, need := range r.needs {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			all = append(all, need.needed(method)...)
		}
	}
	sort.Strings(all)
	return slices.Compact(all)
}

func servesUsers(audiences []Audience) bool {
	return slices.Contains(audiences, Tenant) || slices.Contains(audiences, Admin) || slices.Contains(audiences, Installer)
}

func (r *Routes) guard(audiences []Audience, need Requirement, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		caller := CallerAudience(req)
		if admits(audiences, caller) {
			if lacksFeature(req, caller, need) {
				r.refused(req, caller, "feature_off", true)
				NotFound(w, req)
				return
			}
			if r.lacksPermission(req, caller, audiences, need) {
				r.refused(req, caller, "missing_permission", r.enforcePermissions)
				if r.enforcePermissions {
					NotFound(w, req)
					return
				}
			}
			next.ServeHTTP(r.hidingForbidden(w, req, caller), req)
			return
		}
		// A presented token that did not verify has usually expired; 401 makes the portal refresh it.
		if r.enforce && caller == Public && presentsCredentials(req) {
			writeUnauthorized(w, "missing or invalid authorization")
			return
		}
		r.refused(req, caller, "audience_not_served", r.enforce)
		if !r.enforce {
			next.ServeHTTP(w, req)
			return
		}
		NotFound(w, req)
	})
}

func (r *Routes) refused(req *http.Request, caller Audience, reason string, enforced bool) {
	refusal := Refusal{
		Method:   req.Method,
		Path:     req.URL.Path,
		IP:       clientIP(req),
		Audience: string(caller),
		Reason:   reason,
	}
	if r.log != nil {
		r.log.Warn("route_refused", "method", refusal.Method, "path", refusal.Path, "ip", refusal.IP,
			"caller", refusal.Audience, "reason", reason, "enforced", enforced)
	}
	// Only enforced refusals count toward IP blocking, or a route-table gap would block real users.
	if enforced && r.report != nil {
		r.report(refusal)
	}
}

func (r *Routes) lacksPermission(req *http.Request, caller Audience, audiences []Audience, need Requirement) bool {
	if caller == Public || caller == Service || slices.Contains(audiences, Public) {
		return false
	}
	claims, ok := ClaimsFromRequest(req)
	return !ok || !permitted(claims, need, req.Method)
}

// lacksFeature applies to tenant users only.
func lacksFeature(req *http.Request, caller Audience, need Requirement) bool {
	if len(need.features) == 0 || caller != Tenant {
		return false
	}
	claims, ok := ClaimsFromRequest(req)
	return ok && claims != nil && !featuresOn(claims, need)
}

func presentsCredentials(req *http.Request) bool {
	return req.Header.Get("Authorization") != "" || req.Header.Get(identity.ServiceTokenHeader) != ""
}

func admits(audiences []Audience, caller Audience) bool {
	for _, audience := range audiences {
		if audience == Public || audience == caller {
			return true
		}
	}
	return false
}

// CallerAudience treats an unknown portal as nobody: falling back to tenant
// would let another portal's token onto tenant routes.
func CallerAudience(req *http.Request) Audience {
	claims, ok := ClaimsFromRequest(req)
	switch {
	case !ok || claims == nil:
		return Public
	case claims.Service != "":
		return Service
	case claims.Portal == identity.PortalAdmin:
		return Admin
	case claims.Portal == identity.PortalTenant:
		return Tenant
	case claims.Portal == identity.PortalInstaller:
		return Installer
	default:
		return Public
	}
}

// hidingForbidden turns a handler's own 403 into the not-found answer. 401 is
// left alone: the portals rely on it to refresh tokens.
func (r *Routes) hidingForbidden(w http.ResponseWriter, req *http.Request, caller Audience) http.ResponseWriter {
	return &forbiddenHider{passThroughWriter: passThroughWriter{w}, routes: r, req: req, caller: caller}
}

type forbiddenHider struct {
	passThroughWriter
	routes  *Routes
	req     *http.Request
	caller  Audience
	swallow bool
}

func (f *forbiddenHider) WriteHeader(status int) {
	if status != http.StatusForbidden {
		f.ResponseWriter.WriteHeader(status)
		return
	}
	f.routes.refused(f.req, f.caller, "forbidden", f.routes.enforce)
	if !f.routes.enforce {
		f.ResponseWriter.WriteHeader(status)
		return
	}
	f.swallow = true
	NotFound(f.ResponseWriter, f.req)
}

func (f *forbiddenHider) Write(body []byte) (int, error) {
	if f.swallow {
		return len(body), nil
	}
	return f.ResponseWriter.Write(body)
}
