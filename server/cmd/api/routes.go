package main

import (
	"igloo/cmd/internal/helpers"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

func (app *Application) InitRouter() {
	router := chi.NewRouter()
	router.Use(middleware.RequestID)
	router.Use(clientIPMiddleware(app.Config.TrustedProxies))
	router.Use(app.RequestLogger)
	router.Use(middleware.Recoverer)

	router.With(app.DeviceTokenAuth, app.LoadSessionReadOnly, app.IsAuth).Get("/api/watch-rooms/{id}/ws", app.WatchRoomWebSocket)

	// A static document needs no session, so it stays outside the session
	// group.
	router.Get("/api/openapi.json", app.ServeOpenAPIDocument)

	router.Group(func(r chi.Router) {
		r.Use(app.RejectCrossOriginChanges)
		r.Use(app.LoadAndSaveSession)
		// The session middleware is where io.ReaderFrom is lost, so restore it
		// immediately inside.
		r.Use(restoreSendfile)
		app.registerAPIRoutes(r)
	})

	// The SPA's files never read the session, so they skip it: its Vary: Cookie
	// made browsers revalidate year-cached assets whenever the cookie changed.
	// /api paths still resolve to the API routes above.
	// HEAD needs its own registration: chi resolves methods separately, so a
	// GET-only route answers HEAD with 405.
	router.Get("/*", app.ServeFrontend)
	router.Head("/*", app.ServeFrontend)

	app.Router = router
}

func (app *Application) registerAPIRoutes(r chi.Router) {
	r.Route("/api", func(r chi.Router) {
		r.Get("/health", app.HealthCheck)
		r.Post("/auth/login", app.AuthenticateUser)
		r.Post("/auth/device-login", app.AuthenticateDevice)
		r.With(app.DeviceTokenAuth, app.IsAuth).Get("/auth/user", app.GetCurrentAuthUser)
		r.Post("/quick-connect/initiate", app.InitiateQuickConnect)
		r.Post("/quick-connect/redeem", app.RedeemQuickConnect)
		app.registerAuthenticatedAPIRoutes(r)
	})
}

func (app *Application) registerAuthenticatedAPIRoutes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(app.DeviceTokenAuth)
		r.Use(app.IsAuth)

		app.registerAuthRoutes(r)
		app.registerDeviceRoutes(r)
		app.registerUserRoutes(r)
		app.registerNotificationRoutes(r)
		r.Get("/static/*", app.ServeStaticFiles)
		app.registerTMDBRoutes(r)
		app.registerYouTubeRoutes(r)
		app.registerSpotifyRoutes(r)
		app.registerSearchRoutes(r)
		r.Get("/continue-watching", app.GetContinueWatching)
		app.registerMovieRoutes(r)
		app.registerShowRoutes(r)
		r.Get("/users", app.GetUsers)
		app.registerAdminUserRoutes(r)
		app.registerWatchRoomRoutes(r)
		app.registerSettingsRoutes(r)
		app.registerMusicRoutes(r)
		app.registerPprof(r)
	})
}

func (app *Application) registerAuthRoutes(r chi.Router) {
	r.Route("/auth", func(r chi.Router) {
		r.Delete("/logout", app.DestroySession)
	})
}

func (app *Application) registerDeviceRoutes(r chi.Router) {
	r.Post("/quick-connect/lookup", app.LookupQuickConnect)
	r.Post("/quick-connect/approve", app.ApproveQuickConnect)

	r.Route("/devices", func(r chi.Router) {
		r.Get("/", app.GetDevices)
		r.Patch("/{id}", app.RenameDevice)
		r.Delete("/{id}", app.RevokeDevice)
	})
}

func (app *Application) registerUserRoutes(r chi.Router) {
	r.Route("/user", func(r chi.Router) {
		r.Put("/name", app.UpdateUserName)
		r.Put("/email", app.UpdateUserEmail)
		r.Put("/password", app.UpdateUserPassword)
		r.Get("/pin", app.GetUserPin)
		r.Put("/pin", app.UpdateUserPin)
		r.Post("/pin/verify", app.VerifyUserPin)
		r.Put("/avatar", app.UpdateUserAvatar)
		r.Post("/avatar/upload", app.UploadUserAvatar)
		r.Delete("/", app.DeleteUserAccount)
		r.Get("/preferences/trailers", app.GetTrailerPreferences)
		r.Put("/preferences/trailers", app.UpdateTrailerPreferences)
	})
}

func (app *Application) registerNotificationRoutes(r chi.Router) {
	r.Route("/notifications", func(r chi.Router) {
		r.Get("/", app.ListNotifications)
		r.Post("/", app.CreateNotification)
		r.Get("/unread-count", app.GetUnreadNotificationCount)
		r.Post("/read-all", app.MarkAllNotificationsRead)
		r.Post("/{id}/read", app.MarkNotificationRead)
		r.Delete("/{id}", app.DeleteNotification)
	})
}

func (app *Application) registerTMDBRoutes(r chi.Router) {
	r.With(app.EndAtShutdown).Get("/people/{id}", app.GetPerson)
	r.Route("/tmdb", func(r chi.Router) {
		r.Get("/status", app.GetTmdbStatus)
		r.Get("/images/{size}/{file}", app.ProxyTmdbImage)
		r.With(app.EndAtShutdown).Post("/movies/search", app.SearchTmdbMovies)
		r.With(app.EndAtShutdown).Get("/movies/in-theaters", app.GetMoviesInTheaters)
		r.With(app.EndAtShutdown).Get("/movies/{id}", app.GetMovieByTmdbID)
	})
}

func (app *Application) registerYouTubeRoutes(r chi.Router) {
	r.Route("/youtube", func(r chi.Router) {
		r.Get("/thumbnails/{key}", app.ProxyYouTubeThumbnail)
	})
}

func (app *Application) registerSpotifyRoutes(r chi.Router) {
	r.Route("/spotify", func(r chi.Router) {
		r.Use(app.EndAtShutdown)
		r.Get("/status", app.GetSpotifyStatus)
		r.Post("/tracks/search", app.SearchSpotifyTracks)
	})
}

func (app *Application) registerSearchRoutes(r chi.Router) {
	r.Route("/search", func(r chi.Router) {
		r.Get("/", app.SearchAll)
		r.Get("/movies", app.SearchMovies)
		r.Get("/shows", app.SearchShows)
		r.Get("/albums", app.SearchAlbums)
		r.Get("/musicians", app.SearchMusicians)
		r.Get("/tracks", app.SearchTracks)
	})
}

func (app *Application) registerMovieRoutes(r chi.Router) {
	r.Route("/movies", func(r chi.Router) {
		r.Get("/latest", app.GetLatestMovies)
		r.Get("/library", app.GetMoviesLibrary)
		r.Get("/stats", app.GetMoviesStats)
		r.Get("/liked", app.GetLikedMovies)
		r.Get("/{id}/like-status", app.GetMovieLikeStatus)
		r.Get("/genres", app.GetMovieGenresList)
		r.Get("/genres/{genreId}/movies", app.GetMoviesByGenreLibrary)
		app.registerMoviePlaylistRoutes(r)
		r.Get("/details/{id}", app.GetMovieDetails)
		r.Get("/{id}/technical-details", app.GetMovieTechnicalDetails)
		r.Get("/{id}/watch-progress", app.GetMovieWatchProgress)
		r.Post("/{id}/like", app.ToggleLikeMovie)
		r.Put("/{id}/watch-progress", app.UpdateMovieWatchProgress)
		r.Delete("/{id}/watch-progress", app.DeleteMovieWatchProgress)
		r.Put("/{id}/watch-progress/watched", app.SetMovieWatched)
		r.Get("/{id}/preroll", app.GetMoviePreroll)
		r.Post("/{id}/hls/session/stop", app.StopPersonalHLSSession)
		r.Get("/{id}/hls/{profile}/"+helpers.HLS_PLAYLIST_FILENAME, app.HLSManifest)
		r.Get("/{id}/hls/{profile}/{filename}", app.HLSSegment)
		r.Get("/{id}/stream", app.StreamMovie)
		r.Head("/{id}/stream", app.StreamMovie)
		r.Get("/{id}/subtitles/{trackIndex}/web.vtt", app.SubtitleWebVTT)
		r.Get("/{id}/subtitles/{trackIndex}/stream.mkv", app.SubtitleStream)

		r.With(app.RequireAdmin, app.EndAtShutdown).Put("/{id}/identify", app.IdentifyMovie)
		r.With(app.RequireAdmin).Patch("/{id}", app.UpdateMovieMetadata)
		r.With(app.RequireAdmin).Delete("/{id}", app.DeleteMovie)
	})
}

func (app *Application) registerShowRoutes(r chi.Router) {
	r.Route("/shows", func(r chi.Router) {
		r.Get("/latest", app.GetLatestShows)
		r.Get("/library", app.GetShowsLibrary)
		r.Get("/stats", app.GetShowsStats)
		r.Get("/genres", app.GetShowGenresList)
		r.Get("/genres/{genreId}/shows", app.GetShowsByGenreLibrary)
		r.Get("/details/{id}", app.GetShowDetails)
		r.Get("/{id}/seasons/{seasonNumber}/episodes", app.GetShowSeasonEpisodes)
		// Mirrors the movie routes; the static "episodes" segment wins over
		// "{id}" in chi.
		r.Route("/episodes/{id}", func(r chi.Router) {
			r.Get("/", app.GetShowEpisode)
			r.Get("/technical-details", app.GetShowEpisodeTechnicalDetails)
			r.With(app.RequireAdmin, app.EndAtShutdown).Get("/tmdb-candidates", app.GetShowEpisodeTmdbCandidates)
			r.With(app.RequireAdmin, app.EndAtShutdown).Put("/match", app.MatchShowEpisode)
			r.Get("/watch-progress", app.GetEpisodeWatchProgress)
			r.Put("/watch-progress", app.UpdateEpisodeWatchProgress)
			r.Delete("/watch-progress", app.DeleteEpisodeWatchProgress)
			r.Put("/watch-progress/watched", app.SetEpisodeWatched)
			r.Post("/hls/session/stop", app.StopEpisodeHLSSession)
			r.Get("/hls/{profile}/"+helpers.HLS_PLAYLIST_FILENAME, app.EpisodeHLSManifest)
			r.Get("/hls/{profile}/{filename}", app.EpisodeHLSSegment)
			r.Get("/stream", app.StreamEpisode)
			r.Head("/stream", app.StreamEpisode)
			r.Get("/subtitles/{trackIndex}/web.vtt", app.EpisodeSubtitleWebVTT)
			r.Get("/subtitles/{trackIndex}/stream.mkv", app.EpisodeSubtitleStream)
		})
	})
}

func (app *Application) registerMoviePlaylistRoutes(r chi.Router) {
	r.Route("/playlists", func(pr chi.Router) {
		pr.Get("/{id}/movies", app.GetMoviePlaylistMovies)
		pr.Post("/{id}/movies", app.AddMoviesToMoviePlaylist)
		pr.Delete("/{id}/movies/{movieId}", app.RemoveMovieFromMoviePlaylist)
		pr.Get("/{id}/collaborators", app.GetMoviePlaylistCollaborators)
		pr.Post("/{id}/collaborators", app.AddMoviePlaylistCollaborator)
		pr.Delete("/{id}/collaborators/{userId}", app.RemoveMoviePlaylistCollaborator)
		pr.Get("/", app.GetMoviePlaylists)
		pr.Post("/", app.CreateMoviePlaylist)
		pr.Get("/{id}", app.GetMoviePlaylist)
		pr.Put("/{id}", app.UpdateMoviePlaylist)
		pr.Delete("/{id}", app.DeleteMoviePlaylist)
	})
}

func (app *Application) registerAdminUserRoutes(r chi.Router) {
	r.Route("/admin/users", func(r chi.Router) {
		r.Use(app.RequireAdmin)
		r.Get("/", app.AdminGetUsers)
		r.Post("/", app.AdminCreateUser)
		r.Patch("/{id}", app.AdminUpdateUser)
		r.Delete("/{id}", app.AdminDeleteUser)
		r.Put("/{id}/password", app.AdminResetUserPassword)
	})
}

func (app *Application) registerWatchRoomRoutes(r chi.Router) {
	r.Route("/watch-rooms", func(r chi.Router) {
		r.Get("/", app.GetWatchRooms)
		r.Post("/", app.CreateWatchRoom)
		r.Get("/{id}", app.GetWatchRoom)
		r.Post("/{id}/join", app.JoinWatchRoom)
		r.Post("/{id}/leave", app.LeaveWatchRoom)
		r.Put("/{id}/members", app.UpdateWatchRoomMembers)
		r.Put("/{id}/settings", app.UpdateWatchRoomSettings)
		r.Get("/{id}/stream", app.StreamWatchRoomMovie)
		r.Head("/{id}/stream", app.StreamWatchRoomMovie)
		r.Get("/{id}/hls/"+helpers.HLS_PLAYLIST_FILENAME, app.WatchRoomHLSManifest)
		r.Get("/{id}/hls/{filename}", app.WatchRoomHLSSegment)
		r.Delete("/{id}", app.DeleteWatchRoom)
	})
}

func (app *Application) registerSettingsRoutes(r chi.Router) {
	r.Route("/settings", func(r chi.Router) {
		r.Get("/", app.GetSettings)
		r.With(app.RequireAdmin).Get("/general", app.GetGeneralSettings)
		r.With(app.RequireAdmin).Put("/general", app.UpdateGeneralSettings)
		r.With(app.RequireAdmin).Put("/libraries", app.UpdateLibrarySettings)
		r.Get("/playback", app.GetPlaybackSettings)
		r.With(app.RequireAdmin).Put("/playback", app.UpdatePlaybackSettings)
		r.With(app.RequireAdmin).Get("/scan", app.GetScanStatus)
		r.With(app.RequireAdmin).Post("/scan/music", app.TriggerMusicScan)
		r.With(app.RequireAdmin).Post("/scan/movies", app.TriggerMovieScan)
		r.With(app.RequireAdmin).Post("/scan/shows", app.TriggerShowScan)
	})
}

func (app *Application) registerMusicRoutes(r chi.Router) {
	r.Route("/music", func(r chi.Router) {
		r.Get("/stats", app.GetMusicStats)
		r.Get("/album-search/status", app.GetAlbumSearchStatus)
		r.With(app.EndAtShutdown).Post("/album-search", app.SearchAlbumsToRequest)
		app.registerAlbumRoutes(r)
		app.registerMusicianRoutes(r)
		app.registerTrackRoutes(r)
		app.registerPlaylistRoutes(r)
		app.registerUserStatsRoutes(r)
	})
}

func (app *Application) registerAlbumRoutes(r chi.Router) {
	r.Route("/albums", func(r chi.Router) {
		r.Get("/", app.GetAlbumsAlphabetical)
		r.Get("/details/{id}", app.GetAlbumDetails)
		r.Get("/latest", app.GetLatestAlbums)
		r.With(app.RequireAdmin).Delete("/{id}", app.DeleteAlbum)
		r.With(app.RequireAdmin, app.EndAtShutdown).Post("/{id}/match/search", app.SearchAlbumMatches)
		r.With(app.RequireAdmin, app.EndAtShutdown).Post("/{id}/match", app.FixAlbumMatch)
		r.With(app.RequireAdmin).Delete("/{id}/match", app.ResetAlbumMatch)
		r.With(app.RequireAdmin).Post("/{id}/refresh", app.RefreshAlbum)
	})
}

func (app *Application) registerMusicianRoutes(r chi.Router) {
	r.Route("/musicians", func(r chi.Router) {
		r.Get("/", app.GetMusiciansAlphabetical)
		r.Get("/{id}", app.GetMusicianDetails)
		r.With(app.RequireAdmin, app.EndAtShutdown).Post("/{id}/match/search", app.SearchMusicianMatches)
		r.With(app.RequireAdmin, app.EndAtShutdown).Post("/{id}/match", app.FixMusicianMatch)
		r.With(app.RequireAdmin).Delete("/{id}/match", app.ResetMusicianMatch)
		r.With(app.RequireAdmin).Post("/{id}/refresh", app.RefreshMusician)
	})
}

func (app *Application) registerTrackRoutes(r chi.Router) {
	r.Route("/tracks", func(r chi.Router) {
		r.Get("/", app.GetTracksAlphabetical)
		r.Get("/shuffle", app.GetShuffleTracks)
		r.Get("/details/{id}", app.GetTrackByID)
		r.Get("/{id}/stream", app.StreamTrack)
		r.Head("/{id}/stream", app.StreamTrack)
		r.Post("/{id}/like", app.ToggleLikeTrack)
		r.Get("/liked", app.GetLikedTracks)
		r.Get("/liked-ids", app.GetLikedTrackIDsForUser)
	})
}

func (app *Application) registerPlaylistRoutes(r chi.Router) {
	r.Route("/playlists", func(r chi.Router) {
		r.Get("/", app.GetPlaylists)
		r.Post("/", app.CreatePlaylist)
		r.Get("/{id}", app.GetPlaylist)
		r.Put("/{id}", app.UpdatePlaylist)
		r.Delete("/{id}", app.DeletePlaylist)
		r.Get("/{id}/tracks", app.GetPlaylistTracks)
		r.Post("/{id}/tracks", app.AddTracksToPlaylist)
		r.Delete("/{id}/tracks/{trackId}", app.RemoveTrackFromPlaylist)
		r.Put("/{id}/tracks/reorder", app.ReorderPlaylistTracks)
		r.Get("/{id}/collaborators", app.GetPlaylistCollaborators)
		r.Post("/{id}/collaborators", app.AddCollaborator)
		r.Delete("/{id}/collaborators/{userId}", app.RemoveCollaborator)
	})
}

func (app *Application) registerUserStatsRoutes(r chi.Router) {
	r.Route("/user-stats", func(r chi.Router) {
		r.Post("/play", app.RecordPlayEvent)
		r.Get("/overview", app.GetUserListeningStats)
		r.Get("/top-tracks", app.GetUserTopTracks)
		r.Get("/top-musicians", app.GetUserTopMusicians)
		r.Get("/top-genres", app.GetUserTopGenres)
		r.Get("/top-albums", app.GetUserTopAlbums)
		r.Get("/recently-played", app.GetUserRecentlyPlayed)
	})
}
