package delivery

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	api "github.com/Neratus/geoguide/internal/delivery/gen/openapi"
	"github.com/Neratus/geoguide/internal/delivery/middleware"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/usecase/catalog"
	"github.com/Neratus/geoguide/internal/usecase/content"
	"github.com/labstack/echo/v4"
)

// WithInstance exposes deployment-owned labels, never request-supplied values.
func WithInstance(next http.Handler, role string) http.Handler {
	instance := os.Getenv("GEOGUIDE_INSTANCE")
	if instance == "" {
		instance = role
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-GeoGuide-Instance", instance)
		w.Header().Set("X-GeoGuide-Role", role)
		next.ServeHTTP(w, r)
	})
}

// NewReadOnlyRouter registers only anonymous, side-effect-free REST operations.
// Do not register the full ServerInterface: its remaining dependencies are nil.
func NewReadOnlyRouter(country interfaces.CountryRepository, city interfaces.CityRepository, place interfaces.PlaceRepository, static interfaces.StaticPageRepository, ready func(context.Context) error) *echo.Echo {
	log := slog.Default()
	srv := &Server{
		getCountriesUC:        catalog.NewGetCountriesUseCase(country, city, static, log),
		getCountryUC:          catalog.NewGetCountryUseCase(country, city, static, log),
		getCitiesByCountryUC:  catalog.NewGetCitiesByCountryUseCase(city, static, log),
		getCityUC:             catalog.NewGetCityUseCase(city, static, log),
		searchCitiesUC:        catalog.NewSearchCitiesUseCase(city, log),
		getDistrictsUC:        catalog.NewGetDistrictsByCityUseCase(city, log),
		getTransportNodesUC:   catalog.NewGetTransportNodesByCityUseCase(city, log),
		getPlacesByCityUC:     catalog.NewGetPlacesByCityUseCase(place, static, log),
		getPlacesByCategoryUC: catalog.NewGetPlacesByCategoryUseCase(place, static, log),
		getHolidaysByDateUC:   catalog.NewGetHolidaysByDateUseCase(country, log),
		getStaticPageUC:       content.NewGetStaticPageByIDUseCase(static, log),
	}
	e := echo.New()
	e.Use(middleware.LoggerEcho)
	e.Use(readOnlyGuard)
	for _, route := range publicReadRoutes(srv) {
		e.GET(route.path, route.handler)
		e.HEAD(route.path, route.handler)
	}
	for _, route := range []readRoute{
		{"/health", func(c echo.Context) error { return c.String(http.StatusOK, "alive\n") }},
		{"/ready", func(c echo.Context) error {
			ctx, cancel := context.WithTimeout(c.Request().Context(), 3*time.Second)
			defer cancel()
			if ready(ctx) != nil {
				return c.String(http.StatusServiceUnavailable, "not ready\n")
			}
			return c.String(http.StatusOK, "ready\n")
		}},
	} {
		e.GET(route.path, route.handler)
		e.HEAD(route.path, route.handler)
	}
	return e
}

func readOnlyGuard(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		r := c.Request()
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) || len(r.Header.Values("Authorization")) > 0 {
			return c.JSON(http.StatusForbidden, map[string]string{"code": "READ_ONLY_INSTANCE", "message": "Use the primary API for this operation"})
		}
		return next(c)
	}
}

// Keep the same HEAD registrations on the primary and read-only servers.
type readRoute struct {
	path    string
	handler echo.HandlerFunc
}

func publicReadRoutes(srv *Server) []readRoute {
	wrapper := api.ServerInterfaceWrapper{Handler: srv}
	return []readRoute{
		{"/api/v1/countries", wrapper.GetCountries},
		{"/api/v1/countries/:id", wrapper.GetCountry},
		{"/api/v1/countries/:countryId/cities", wrapper.GetCitiesByCountry},
		{"/api/v1/cities", wrapper.SearchCities},
		{"/api/v1/cities/:id", wrapper.GetCity},
		{"/api/v1/cities/:cityId/districts", wrapper.GetDistrictsByCity},
		{"/api/v1/cities/:cityId/transports", wrapper.GetTransportNodesByCity},
		{"/api/v1/places", wrapper.GetPlaces},
		{"/api/v1/holidays", wrapper.GetHolidaysByDate},
		{"/api/v1/files/:id", wrapper.GetStaticPage},
	}
}
