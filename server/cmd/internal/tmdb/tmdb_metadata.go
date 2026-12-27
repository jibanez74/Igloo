package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/providerhttp"
)

var ErrNoMoviesFound = errors.New("no movies found with the given query")

type TmdbVideoResult struct {
	ID       string `json:"id"`
	Key      string `json:"key"`
	Name     string `json:"name"`
	Site     string `json:"site"`
	Type     string `json:"type"`
	Official bool   `json:"official"`
}

func (v TmdbVideoResult) ExtraVideoType() string {
	switch strings.ToLower(strings.TrimSpace(v.Type)) {
	case "trailer", "teaser":
		return "trailer"
	case "featurette", "behind the scenes", "clip", "bloopers", "interview":
		return "special_feature"
	default:
		return "other"
	}
}

func (v TmdbVideoResult) ExtraVideoSite() string {
	site := strings.ToLower(strings.TrimSpace(v.Site))
	known := site == "youtube" || site == "vimeo"
	if !known {
		return "other"
	}
	return site
}

type ProductionCompany struct {
	ID            int    `json:"id"`
	LogoPath      string `json:"logo_path"`
	Name          string `json:"name"`
	OriginCountry string `json:"origin_country"`
}

type Genre struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type CastCredit struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Character   string `json:"character"`
	ProfilePath string `json:"profile_path"`
	Order       int    `json:"order"`
}

type CrewCredit struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Job         string `json:"job"`
	Department  string `json:"department"`
	ProfilePath string `json:"profile_path"`
}

// Serialized straight to the client, so a field with no Go reader may be used:
// check docs/openapi.json and web/src before dropping one.
type TmdbMovie struct {
	TmdbID              int                 `json:"id"`
	Title               string              `json:"title"`
	OriginalTitle       string              `json:"original_title"`
	Overview            string              `json:"overview"`
	ReleaseDate         string              `json:"release_date"`
	PosterPath          string              `json:"poster_path"`
	BackdropPath        string              `json:"backdrop_path"`
	Popularity          float64             `json:"popularity"`
	VoteAverage         float64             `json:"vote_average"`
	VoteCount           int                 `json:"vote_count"`
	Adult               bool                `json:"adult"`
	OriginalLang        string              `json:"original_language"`
	GenreIDs            []int               `json:"genre_ids"`
	Video               bool                `json:"video"`
	Runtime             int                 `json:"runtime"`
	Status              string              `json:"status"`
	Tagline             string              `json:"tagline"`
	Budget              int64               `json:"budget"`
	Revenue             int64               `json:"revenue"`
	Homepage            string              `json:"homepage"`
	ImdbID              string              `json:"imdb_id"`
	ProductionCompanies []ProductionCompany `json:"production_companies"`
	Genres              []Genre             `json:"genres"`
	Credits             struct {
		Cast []CastCredit `json:"cast"`
		Crew []CrewCredit `json:"crew"`
	} `json:"credits"`
	Videos struct {
		Results []TmdbVideoResult `json:"results"`
	} `json:"videos"`
	ReleaseDates struct {
		Results []struct {
			ISO3166_1    string `json:"iso_3166_1"`
			ReleaseDates []struct {
				Certification string `json:"certification"`
			} `json:"release_dates"`
		} `json:"results"`
	} `json:"release_dates"`
}

func (m *TmdbMovie) Certification() string {
	firstCert := ""
	for _, r := range m.ReleaseDates.Results {
		for _, rd := range r.ReleaseDates {
			c := strings.TrimSpace(rd.Certification)
			if c == "" {
				continue
			}
			if r.ISO3166_1 == tmdbCertificationCountry {
				return c
			}
			if firstCert == "" {
				firstCert = c
			}
		}
	}
	return firstCert
}

func (t *tmdbClient) GetTmdbMovieByID(ctx context.Context, movie *TmdbMovie) error {
	if movie.TmdbID == 0 {
		return errors.New("tmdb id is required")
	}

	if cached, ok := t.getMovie(movie.TmdbID); ok {
		*movie = cached.clone()
		return nil
	}

	params := url.Values{"append_to_response": {"credits,videos,release_dates"}}

	err := t.getDecoded(ctx, fmt.Sprintf("/movie/%d", movie.TmdbID), params, "unable to get movie from tmdb", movie)
	if err != nil {
		return err
	}

	cached := movie.clone()
	t.setMovie(movie.TmdbID, &cached)
	return nil
}

func (t *tmdbClient) SearchMoviesByTitleAndYear(ctx context.Context, title string, year ...int) ([]TmdbMovie, error) {
	if title == "" {
		return nil, errors.New("movie title is required")
	}

	params := url.Values{"query": {title}, "include_adult": {"false"}}

	hasYear := len(year) > 0 && year[0] > 0
	if hasYear {
		params.Add("year", fmt.Sprintf("%d", year[0]))
	}

	results, err := t.getMovieList(ctx, "/search/movie", params, "unable to search movies from tmdb")
	if err != nil {
		return nil, err
	}

	if len(results) == 0 && hasYear {
		params.Del("year")
		results, err = t.getMovieList(ctx, "/search/movie", params, "unable to search movies from tmdb")
		if err != nil {
			return nil, err
		}
	}

	if len(results) == 0 {
		return nil, ErrNoMoviesFound
	}
	return results, nil
}

func (t *tmdbClient) GetMoviesInTheaters(ctx context.Context) ([]*TmdbMovie, error) {
	cached, _ := t.inTheaters.Get(inTheatersCacheKey)
	results, found := cached.([]TmdbMovie)
	if !found {
		params := url.Values{"language": {tmdbRequestLanguage}, "page": {"1"}, "region": {tmdbRequestRegion}}

		fetched, err := t.getMovieList(ctx, "/movie/now_playing", params, "unable to get movies in theaters from tmdb")
		if err != nil {
			return nil, err
		}

		results = fetched
		// An empty list is not kept, so the preroll pool's short retry reaches TMDB
		// again.
		if len(results) > 0 {
			t.inTheaters.Set(inTheatersCacheKey, results, tmdbInTheatersCacheTTL)
		}
	}

	// Each call gets its own copies, so no caller can change the cached list.
	pointers := make([]*TmdbMovie, len(results))
	for i := range results {
		movie := results[i].clone()
		pointers[i] = &movie
	}
	return pointers, nil
}

func (m TmdbMovie) clone() TmdbMovie {
	m.GenreIDs = slices.Clone(m.GenreIDs)
	m.ProductionCompanies = slices.Clone(m.ProductionCompanies)
	m.Genres = slices.Clone(m.Genres)
	m.Credits.Cast = slices.Clone(m.Credits.Cast)
	m.Credits.Crew = slices.Clone(m.Credits.Crew)
	m.Videos.Results = slices.Clone(m.Videos.Results)
	m.ReleaseDates.Results = slices.Clone(m.ReleaseDates.Results)
	for i := range m.ReleaseDates.Results {
		m.ReleaseDates.Results[i].ReleaseDates = slices.Clone(m.ReleaseDates.Results[i].ReleaseDates)
	}
	return m
}

func (t *tmdbClient) requestURL(path string, params url.Values) string {
	params.Set("api_key", t.key)
	return fmt.Sprintf("%s%s?%s", t.baseURL, path, params.Encode())
}

func (t *tmdbClient) getMovieList(ctx context.Context, path string, params url.Values, statusFallback string) ([]TmdbMovie, error) {
	var response struct {
		Results []TmdbMovie `json:"results"`
	}
	err := t.getDecoded(ctx, path, params, statusFallback, &response)
	if err != nil {
		return nil, err
	}
	return response.Results, nil
}

// getDecoded decodes a 200 body into out; any other status is an error.
func (t *tmdbClient) getDecoded(ctx context.Context, path string, params url.Values, statusFallback string, out any) error {
	body, statusCode, err := t.getJSON(ctx, t.requestURL(path, params))
	if err != nil {
		return err
	}
	if statusCode != http.StatusOK {
		return tmdbStatusError(statusCode, statusFallback)
	}
	return json.Unmarshal(body, out)
}

func (t *tmdbClient) getJSON(ctx context.Context, requestURL string) ([]byte, int, error) {
	maxAttempts := max(t.maxRetries, 1)
	for attempt := 0; ; attempt++ {
		err := ctx.Err()
		if err != nil {
			return nil, 0, err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
		if err != nil {
			return nil, 0, err
		}

		req.Header.Add("Accept", "application/json")
		req.Header.Add("Content-Type", "application/json")

		// A transport or read failure, and a retryable status, are retried
		// until the last attempt, which returns whatever it got.
		var header http.Header
		var bodyBytes []byte
		resp, err := t.httpClient.Do(req)
		if err == nil {
			header = resp.Header
			bodyBytes, err = io.ReadAll(io.LimitReader(resp.Body, tmdbMaxResponseBytes))
			resp.Body.Close()
		}

		lastAttempt := attempt == maxAttempts-1
		if err != nil && lastAttempt {
			return nil, 0, providerhttp.HideURL(err)
		}
		if err == nil && (lastAttempt || !retryableTmdbStatus(resp.StatusCode)) {
			return bodyBytes, resp.StatusCode, nil
		}

		err = helpers.SleepContext(ctx, t.retryDelay(header, attempt))
		if err != nil {
			return nil, 0, err
		}
	}
}

func retryableTmdbStatus(statusCode int) bool {
	return statusCode == http.StatusTooManyRequests || statusCode >= http.StatusInternalServerError
}

type StatusError struct {
	StatusCode int
	Message    string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("tmdb status %d: %s", e.StatusCode, e.Message)
}

func IsNotFound(err error) bool {
	var status *StatusError
	return errors.As(err, &status) && status.StatusCode == http.StatusNotFound
}

func ProviderFailure(err error) (authentication, transient bool) {
	var status *StatusError
	isStatus := errors.As(err, &status)
	if isStatus {
		return status.StatusCode == http.StatusUnauthorized || status.StatusCode == http.StatusForbidden, retryableTmdbStatus(status.StatusCode)
	}
	// The provider answered: asking again returns the same thing.
	answered := errors.Is(err, ErrNoMoviesFound) || errors.Is(err, ErrNoShowsFound) || errors.Is(err, ErrInvalidSeason)
	return false, err != nil && !answered
}

func tmdbStatusError(statusCode int, fallback string) error {
	if statusCode == http.StatusTooManyRequests {
		return &StatusError{StatusCode: statusCode, Message: "rate limit exceeded for tmdb"}
	}
	return &StatusError{StatusCode: statusCode, Message: fallback}
}

func (t *tmdbClient) retryDelay(headers http.Header, attempt int) time.Duration {
	retryAfter, ok := helpers.RetryAfter(headers, time.Now())
	if ok {
		return min(retryAfter, tmdbHTTPRetryMaxDelay)
	}

	delay := t.retryBaseDelay
	if delay <= 0 {
		delay = tmdbHTTPRetryBaseDelay
	}
	return min(delay<<attempt, tmdbHTTPRetryMaxDelay)
}
