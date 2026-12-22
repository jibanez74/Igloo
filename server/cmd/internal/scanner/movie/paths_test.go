package movie

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
)

func TestAllowDirectorySkipsExtrasFolders(t *testing.T) {
	for path, want := range map[string]bool{
		"extras":                             false,
		"Trailers":                           false,
		"Inception/Extras":                   false,
		"comedy/Inception/Sample":            false,
		"Heat (1995)/Behind The Scenes":      false,
		"Heat (1995)/behind.the.scenes":      false,
		"Heat (1995)/Deleted-Scenes":         false,
		"Heat (1995)/BehindTheScenes":        false,
		"Heat (1995)/backdrops":              false,
		"Heat (1995)/Featurettes":            false,
		"Heat (1995)/Shorts":                 false,
		"Heat (1995) {tmdb-949}/Other":       false,
		"Heat (1995)/Interviews":             false,
		"Heat (1995)":                        true,
		"Heat (1995)/Disc 1":                 true,
		"shorts":                             true,
		"(1995)/Shorts":                      true,
		"[Heat (1995)]/Shorts":               true,
		"Heat (1995)/Extras [1080p]":         false,
		"Heat [1995]/Shorts":                 false,
		"pixar/Shorts":                       true,
		"other":                              true,
		"Extras (2005)":                      true,
		"The Interview (2014)":               true,
		"Trailer Park Boys The Movie (2006)": true,
	} {
		got := AllowDirectory("/movies", filepath.Join("/movies", path))
		if got != want {
			t.Errorf("AllowDirectory(%q) = %v, want %v", path, got, want)
		}
	}
	// The library's own folder is not a film's, whatever it is called.
	if !AllowDirectory("/media/Films (2020)", "/media/Films (2020)/shorts") {
		t.Error("a folder of the library itself was read as a film's extras")
	}
}

func TestIsExtra(t *testing.T) {
	for path, want := range map[string]bool{
		"trailer.mkv":                                true,
		"Sample.mkv":                                 true,
		"trailer-2.mp4":                              true,
		"Heat-trailer.mkv":                           true,
		"Heat - Trailer.mkv":                         true,
		"Heat (1995)-trailer1.mkv":                   true,
		"Heat (1995) Trailer.mkv":                    true,
		"Heat.1995.trailer.mkv":                      true,
		"Le Manoir (1896) Trailer.mkv":               true,
		"heat.1995.1080p.bluray.x264-grp.sample.mkv": true,
		"heat.1995.1080p.bluray.x264-grp-sample.mkv": true,
		"Making Of-featurette.mkv":                   true,
		"On Set-behindthescenes.mkv":                 true,
		"Heat (1995)-deletedscene.mkv":               true,
		"Heat (1995)-deleted.mkv":                    true,
		"Heat (1995)-short.mkv":                      true,
		"Avatar (2009)/Bar Fight-deleted.mp4":        true,
		"Avatar (2009)/Jake's Story-interview.mkv":   true,
		"Avatar (2009)/Taking Flight-short2.mkv":     true,
		"Avatar (2009)/Official Trailer.mkv":         true,
		"Avatar (2009)/Teaser.Trailer.1.mkv":         true,

		"Heat (1995).mkv":                            false,
		"Heat.1995.1080p.x264-OTHER.mkv":             false,
		"Heat (1995)/Heat.1995.1080p.x264-OTHER.mkv": false,
		"The-Big-Short.mkv":                          false,
		"The Big Short (2015)/The-Big-Short.mkv":     false,
		"The.Big.Short.2015.mp4":                     false,
		"The-Interview.mkv":                          false,
		"The Interview (2014)/The-Interview.mkv":     false,
		"The-Trailer.mkv":                            false,
		"The Trailer (2014)/The Trailer.mkv":         false,
		"Red Trailer.mkv":                            false,
		"Trailer.2019.mkv":                           false,
		"Free Sample.mkv":                            false,
		"(2012) Free Sample.mkv":                     false,
		"Free Sample (2012)/Free Sample.mkv":         false,
		"Sample People (2000).mkv":                   false,
		"Extras (2005)/Extras.mkv":                   false,
		"Trailer Park Boys The Movie (2006).mkv":     false,
		"The.Big.Bad.Fox.And.Other.Tails.2017.mkv":   false,
		"Blade.Runner.2049.2017.mkv":                 false,

		"Trailer (2014)/Trailer.mkv":                                     false,
		"The Trailer (2014)/The-Trailer.mkv":                             false,
		"The Long, Long Trailer (1954)/The-Long-Long-Trailer.mkv":        false,
		"Big Short, The (2015)/The-Big-Short.mkv":                        false,
		"The Interview (2014)/Seth Rogen-interview.mp4":                  true,
		"Brothers (2009)/Alternate Ending-other.mkv":                     true,
		"Trailer Park Boys The Movie (2006)/Trailer.mkv":                 true,
		"Heat (1995)/the-trailer.mkv":                                    true,
		"Heat - Trailer 2.mkv":                                           true,
		"Heat (1995)/Pacino-interview-1.mkv":                             true,
		"Heat (1995)-short 2.mkv":                                        true,
		"(2014) The Interview/The-Interview.mkv":                         false,
		"(2014) The Interview/Seth Rogen-interview.mkv":                  true,
		"The Interview (2014) {tmdb-228967}/The-Interview.mkv":           false,
		"(2014) The Interview {tmdb-228967}/The-Interview.mkv":           false,
		"[1080p] The Interview (2014)/The-Interview.mkv":                 false,
		"無間道.2002.trailer.mkv":                                           true,
		"[Heat (1995)]/Heat.mkv":                                         false,
		"{Heat (1995)}/Heat.mkv":                                         false,
		"(1995)/Heat.mkv":                                                false,
		"[1080p] (2012) Free Sample.mkv":                                 false,
		"Heat (1995)-trailer [1080p].mkv":                                true,
		"Heat (1995)/Heat [1995] 1080p-OTHER.mkv":                        false,
		"The-Long-Long-Trailer [1954].mkv":                               false,
		"The Long, Long Trailer (1954)/(1954) The-Long-Long-Trailer.mkv": false,
		"The Interview [2014]/The-Interview.mkv":                         false,
		"The Interview (2014)/The Interview (2014)-interview.mkv":        true,
		"Heat [1995] Trailer.mkv":                                        true,
		"Heat.[1995].1080p.sample.mkv":                                   true,
	} {
		got := isExtra("/movies", filepath.Join("/movies", path))
		if got != want {
			t.Errorf("isExtra(%q) = %v, want %v", path, got, want)
		}
	}
	if isExtra("/media/Films (2020)", "/media/Films (2020)/The-Big-Short.mkv") {
		t.Error("the library's own folder was read as a film's")
	}
}

// A library scan and a run of changes the watcher reports skip the same files.
func TestMovieScansSkipExtras(t *testing.T) {
	fixture := setupMovieScanner(t)
	s := fixture.scanner
	probe := &scannertest.CountingProbe{Default: movieScannerMetadataFixture("120")}
	s.Ffprobe = probe
	root := t.TempDir()
	film := scannertest.WriteFile(t, filepath.Join(root, "Heat (1995)", "Heat (1995).mkv"), "film")
	short := scannertest.WriteFile(t, filepath.Join(root, "shorts", "Lava (2014).mkv"), "short")
	extras := []string{
		"Heat (1995)/Heat (1995)-trailer.mkv",
		"Heat (1995)/sample.mkv",
		"Heat (1995)/extras/Making Of.mkv",
		"Heat (1995)/extras/disc 2/Commentary.mkv",
		"Heat (1995)/Shorts/Opening.mkv",
		"Heat (1995)/Pacino-interview.mkv",
	}
	for _, path := range extras {
		scannertest.WriteFile(t, filepath.Join(root, path), path)
	}
	wantCatalog := func(after string) {
		t.Helper()
		got := catalogPaths(t, s)
		if !slices.Equal(got, []string{film, short}) {
			t.Fatalf("catalog after the %s = %q, want only the two films", after, got)
		}
	}

	s.scan(root)

	must.Eq(t, "library scan total", s.Status().Total, 2)
	must.Eq(t, "library scan state", s.Status().State, scanner.StateCompleted)
	must.Eq(t, "probes", probe.Calls(), 2)
	wantCatalog("library scan")

	s.scanChanges(root, scanner.Changes{Paths: extras})
	must.Eq(t, "changes run total", s.Status().Total, 0)
	s.scanChanges(root, scanner.Changes{Paths: []string{"Heat (1995)"}})
	must.Eq(t, "film folder run total", s.Status().Total, 1)
	must.Eq(t, "changes run state", s.Status().State, scanner.StateCompleted)
	wantCatalog("changes runs")
}

// An extra cataloged before the scanner skipped it stays while its file does.
func TestMovieScanKeepsACatalogedExtraUntilItsFileGoes(t *testing.T) {
	fixture := setupMovieScanner(t)
	s := fixture.scanner
	s.Ffprobe = &scannertest.CountingProbe{Default: movieScannerMetadataFixture("120")}
	root := t.TempDir()
	film := scannertest.WriteFile(t, filepath.Join(root, "Heat (1995).mkv"), "film")
	extra := scannertest.WriteFile(t, filepath.Join(root, "Pacino.mkv"), "extra")
	s.scan(root)
	skipped := filepath.Join(root, "Heat-trailer.mkv")
	err := os.Rename(extra, skipped)
	must.NoErr(t, err)
	_, err = s.tx.DB.Exec("UPDATE movies SET file_path = ? WHERE file_path = ?", skipped, extra)
	must.NoErr(t, err)

	s.scan(root)
	got := catalogPaths(t, s)
	if !slices.Equal(got, []string{film, skipped}) {
		t.Fatalf("catalog = %q, want the extra kept", got)
	}

	err = os.Remove(skipped)
	must.NoErr(t, err)
	s.scan(root)
	got = catalogPaths(t, s)
	if !slices.Equal(got, []string{film}) {
		t.Fatalf("catalog = %q, want only the film", got)
	}
}

// A library whose walk finds nothing looks unmounted, and a catch-up keeps its
// films. A trailer left behind shows it is mounted.
func TestMovieCatchUpRemovesAFilmWhoseTrailerIsLeft(t *testing.T) {
	fixture := setupMovieScanner(t)
	s := fixture.scanner
	s.Ffprobe = &scannertest.CountingProbe{Default: movieScannerMetadataFixture("120")}
	root := t.TempDir()
	film := scannertest.WriteFile(t, filepath.Join(root, "Heat (1995).mkv"), "film")
	scannertest.WriteFile(t, filepath.Join(root, "Heat-trailer.mkv"), "trailer")
	s.scan(root)
	must.Eq(t, "films", len(catalogPaths(t, s)), 1)
	err := os.Remove(film)
	must.NoErr(t, err)

	s.scanChanges(root, scanner.Changes{CatchUp: true})
	must.Eq(t, "deleted", s.Status().Deleted, 1)
	must.Eq(t, "films left", len(catalogPaths(t, s)), 0)
}
