package music

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/itunes"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
)

// scanUnderRoot scans files, keyed by their path under root, as a library
// scan of root would.
func scanUnderRoot(t *testing.T, s *Scanner, root string, size int64, files map[string]ffprobe.FormatTags) {
	t.Helper()
	ctx := context.Background()
	results := make(map[string]*ffprobe.FfprobeResult, len(files))
	scanFiles := make([]scanner.ScanFile, 0, len(files))
	for relative, tags := range files {
		path := filepath.Join(root, relative)
		results[path] = testMusicMetadataWithTags(tags)
		scanFiles = append(scanFiles, scanner.ScanFile{Path: path, Ext: strings.TrimPrefix(filepath.Ext(path), "."), Size: size})
	}
	slices.SortFunc(scanFiles, func(a, b scanner.ScanFile) int { return strings.Compare(a.Path, b.Path) })
	s.Ffprobe = newMusicScannerFfprobeByPath(results)
	prepareMusicFixtures(t, scanFiles)
	index, _, err := s.loadMusicScanIndex(ctx, nil, nil)
	if err != nil {
		t.Fatalf("load music scan index: %v", err)
	}
	report := newScanReport(Status{})
	s.processMusicBatch(ctx, newMusicScanContext(index), report, root, scanFiles)
	if report.status.Failed != 0 {
		t.Fatalf("scan failed %d files: %+v", report.status.Failed, s.Logger.(*scannertest.Logger).WarnEntries)
	}
}

type structureTrack struct {
	title, album, albumArtist, albumType string
	disc, index                          int64
	year                                 sql.NullInt64
	credits                              string
}

// structureTracks reads each track under root by its path below it.
func structureTracks(t *testing.T, s *Scanner, root string) map[string]structureTrack {
	t.Helper()
	rows, err := s.tx.DB.Query(`SELECT t.file_path, t.title, COALESCE(a.title,''), COALESCE(a.musician,''), COALESCE(a.album_type,''),
		t.disc, t.track_index, a.year,
		COALESCE((SELECT group_concat(m.name, '|') FROM (SELECT m.name FROM track_musicians tm JOIN musicians m ON m.id=tm.musician_id
			WHERE tm.track_id=t.id ORDER BY m.id) m), '')
		FROM tracks t LEFT JOIN albums a ON a.id=t.album_id`)
	if err != nil {
		t.Fatalf("read tracks: %v", err)
	}
	defer rows.Close()
	tracks := map[string]structureTrack{}
	for rows.Next() {
		var path string
		var track structureTrack
		err = rows.Scan(&path, &track.title, &track.album, &track.albumArtist, &track.albumType, &track.disc, &track.index, &track.year, &track.credits)
		if err != nil {
			t.Fatalf("scan track: %v", err)
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		tracks[relative] = track
	}
	err = rows.Err()
	if err != nil {
		t.Fatalf("read tracks: %v", err)
	}
	return tracks
}

func TestScanResolvesAlbumStructureFromFlagsFoldersAndNames(t *testing.T) {
	s := setupMusicScanner(t)
	root := t.TempDir()
	scanUnderRoot(t, s, root, 5, map[string]ffprobe.FormatTags{
		"Compilations/Pure Dance/01 Singer Alpha - Hit One.mp3":  {Title: "Hit One", Artist: "Singer Alpha", Album: "Pure Dance", Track: "1/3", Compilation: "1"},
		"Compilations/Pure Dance/02 Singer Beta - Hit Two.mp3":   {Title: "Hit Two", Artist: "Singer Beta", Album: "Pure Dance", Track: "2/3", Compilation: "1"},
		"Bruce Springsteen/The River/Disc 1/01 Song 1-1.mp3":     {Title: "Song 1-1", Artist: "Bruce Springsteen", Album: "The River", Track: "1"},
		"Bruce Springsteen/The River/Disc 2/01 Song 2-1.mp3":     {Title: "Song 2-1", Artist: "Bruce Springsteen", Album: "The River", Track: "1"},
		"Bruce Springsteen/Vinyl/Disc 1/02 Side A.mp3":           {Title: "Side A", Artist: "Bruce Springsteen", Album: "Vinyl", Track: "A1", Disc: "Side A"},
		"Dido/No Angel (1999)/01 - Here With Me.mp3":             {},
		"Dido/No Angel (1999)/02 - Hunter.mp3":                   {},
		"Norah Jones - Don't Know Why.mp3":                       {},
		"50 Cent - In da Club.mp3":                               {Title: "In da Club", Artist: "50 Cent"},
		"21 Savage - Bank Account.mp3":                           {},
		"Various Artists/Summer/03 Singer Gamma - Hit Three.mp3": {},
		"Juanes/Mi Sangre/01 La Camisa Negra.flac":               {Title: "La Camisa Negra", Artist: "Juanes", Album: "Mi Sangre"},
		"Juanes/Mi Sangre/04 No Siento Penas.flac":               {Title: "No Siento Penas", Artist: "Juanes feat. Nelly Furtado", Album: "Mi Sangre"},
		"Juanes/Mi Sangre/05 Twice.flac":                         {Title: "Twice", Artist: "Juanes (feat. Juanes)", Album: "Mi Sangre", Track: "5"},
		"Juanes/Mi Sangre/06 Blank Title.flac":                   {Title: "  ", Artist: "Juanes", Album: "Mi Sangre"},
		"Juanes/Mi Sangre/99 Luftballons.flac":                   {Title: "99 Luftballons", Artist: "Juanes", Album: "Mi Sangre"},
	})

	got := structureTracks(t, s, root)
	want := map[string]structureTrack{
		"Compilations/Pure Dance/01 Singer Alpha - Hit One.mp3":  {title: "Hit One", album: "Pure Dance", albumArtist: variousArtists, albumType: "compilation", index: 1, credits: "Singer Alpha"},
		"Compilations/Pure Dance/02 Singer Beta - Hit Two.mp3":   {title: "Hit Two", album: "Pure Dance", albumArtist: variousArtists, albumType: "compilation", index: 2, credits: "Singer Beta"},
		"Bruce Springsteen/The River/Disc 1/01 Song 1-1.mp3":     {title: "Song 1-1", album: "The River", albumArtist: "Bruce Springsteen", disc: 1, index: 1, credits: "Bruce Springsteen"},
		"Bruce Springsteen/The River/Disc 2/01 Song 2-1.mp3":     {title: "Song 2-1", album: "The River", albumArtist: "Bruce Springsteen", disc: 2, index: 1, credits: "Bruce Springsteen"},
		"Bruce Springsteen/Vinyl/Disc 1/02 Side A.mp3":           {title: "Side A", album: "Vinyl", albumArtist: "Bruce Springsteen", credits: "Bruce Springsteen"},
		"Dido/No Angel (1999)/01 - Here With Me.mp3":             {title: "Here With Me", album: "No Angel", albumArtist: "Dido", index: 1, year: sql.NullInt64{Int64: 1999, Valid: true}, credits: "Dido"},
		"Dido/No Angel (1999)/02 - Hunter.mp3":                   {title: "Hunter", album: "No Angel", albumArtist: "Dido", index: 2, year: sql.NullInt64{Int64: 1999, Valid: true}, credits: "Dido"},
		"Norah Jones - Don't Know Why.mp3":                       {title: "Don't Know Why", credits: "Norah Jones"},
		"50 Cent - In da Club.mp3":                               {title: "In da Club", credits: "50 Cent"},
		"21 Savage - Bank Account.mp3":                           {title: "Bank Account", credits: "21 Savage"},
		"Various Artists/Summer/03 Singer Gamma - Hit Three.mp3": {title: "Hit Three", album: "Summer", albumArtist: variousArtists, albumType: "compilation", index: 3, credits: "Singer Gamma"},
		"Juanes/Mi Sangre/01 La Camisa Negra.flac":               {title: "La Camisa Negra", album: "Mi Sangre", albumArtist: "Juanes", index: 1, credits: "Juanes"},
		"Juanes/Mi Sangre/04 No Siento Penas.flac":               {title: "No Siento Penas", album: "Mi Sangre", albumArtist: "Juanes", index: 4, credits: "Juanes|Nelly Furtado"},
		"Juanes/Mi Sangre/05 Twice.flac":                         {title: "Twice", album: "Mi Sangre", albumArtist: "Juanes", index: 5, credits: "Juanes"},
		"Juanes/Mi Sangre/06 Blank Title.flac":                   {title: "Blank Title", album: "Mi Sangre", albumArtist: "Juanes", index: 6, credits: "Juanes"},
		"Juanes/Mi Sangre/99 Luftballons.flac":                   {title: "99 Luftballons", album: "Mi Sangre", albumArtist: "Juanes", credits: "Juanes"},
	}
	for path, wantTrack := range want {
		gotTrack, ok := got[path]
		if !ok {
			t.Errorf("%s: not imported", path)
			continue
		}
		if gotTrack != wantTrack {
			t.Errorf("%s:\n got %+v\nwant %+v", path, gotTrack, wantTrack)
		}
	}
	albums := scannertest.CountRows(t, s.tx.DB, "SELECT COUNT(*) FROM albums")
	if albums != 6 {
		t.Fatalf("albums = %d, want 6: Pure Dance, The River, Vinyl, No Angel, Summer, Mi Sangre", albums)
	}
	var primary string
	err := s.tx.DB.QueryRow("SELECT m.name FROM tracks t JOIN musicians m ON m.id=t.musician_id WHERE t.title='No Siento Penas'").Scan(&primary)
	if err != nil {
		t.Fatalf("read primary artist: %v", err)
	}
	if primary != "Juanes" {
		t.Fatalf("primary artist = %q, want the main credit Juanes", primary)
	}
}

// Every fallback reads a blank tag only, so a fully tagged file resolves the
// same wherever it sits.
func TestResolveTrackFileKeepsFullyTaggedValuesWhereverTheFileSits(t *testing.T) {
	tags := ffprobe.FormatTags{
		Title: "Tagged Title", Artist: "Tagged Artist", AlbumArtist: "Tagged Album Artist", Album: "Tagged Album",
		Track: "7/12", Disc: "2/2", Date: "2001-04-05",
	}
	root := t.TempDir()
	plain := filepath.Join(t.TempDir(), "track.mp3")
	nested := filepath.Join(root, "Compilations", "Other Album (1999)", "Disc 3", "09 - Other Artist - Other Title.mp3")
	s := setupMusicScanner(t)
	s.Ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		plain:  testMusicMetadataWithTags(tags),
		nested: testMusicMetadataWithTags(tags),
	})
	resolve := func(root, path string) *resolvedTrack {
		resolved, err := s.resolveTrackFile(context.Background(), root, scanner.ScanFile{Path: path, Ext: "mp3", Size: 1}, itunes.CatalogIDs{})
		if err != nil {
			t.Fatalf("resolve %s: %v", path, err)
		}
		return resolved
	}
	want := resolve("", plain)
	got := resolve(root, nested)

	type values struct {
		title, sortTitle, artistTag string
		index, disc                 int64
		year                        sql.NullInt64
		album, albumArtist          string
		credits                     int
		compilation                 bool
	}
	read := func(r *resolvedTrack) values {
		return values{r.params.Title, r.params.SortTitle, r.artistTag, r.params.TrackIndex, r.params.Disc, r.params.Year,
			r.album.title, r.album.albumArtist, len(r.musicians), r.tags.compilation}
	}
	if read(got) != read(want) {
		t.Fatalf("nested file resolved %+v, want %+v as at a plain path", read(got), read(want))
	}
}

// The tracks' compilation flag decides the album type over any provider's,
// and the provider's type returns once the flag goes.
func TestAlbumTypeTakesTheCompilationFlagOverTheProviders(t *testing.T) {
	s := setupMusicScanner(t)
	ctx := context.Background()
	root := t.TempDir()
	flagged := map[string]ffprobe.FormatTags{
		"Pure Dance/01.mp3": {Title: "One", Artist: "Singer Alpha", AlbumArtist: variousArtists, Album: "Pure Dance", Compilation: "1"},
		"Pure Dance/02.mp3": {Title: "Two", Artist: "Singer Beta", AlbumArtist: variousArtists, Album: "Pure Dance", Compilation: "1"},
	}
	scanUnderRoot(t, s, root, 5, flagged)
	var albumID int64
	err := s.tx.DB.QueryRow("SELECT id FROM albums WHERE title='Pure Dance'").Scan(&albumID)
	if err != nil {
		t.Fatalf("read album: %v", err)
	}
	albumType := func() string {
		t.Helper()
		var value sql.NullString
		err := s.tx.DB.QueryRow("SELECT album_type FROM albums WHERE id=?", albumID).Scan(&value)
		if err != nil {
			t.Fatalf("read album type: %v", err)
		}
		return value.String
	}
	if albumType() != "compilation" {
		t.Fatalf("album type = %q, want compilation from the flag", albumType())
	}

	err = saveAppleAlbum(ctx, s.Queries, albumID, "album", 0)
	if err != nil {
		t.Fatalf("save provider type: %v", err)
	}
	if albumType() != "compilation" {
		t.Fatalf("album type after a provider match = %q, want the flag's compilation", albumType())
	}
	err = saveAppleAlbum(ctx, s.Queries, albumID, "ep", 0)
	if err != nil {
		t.Fatalf("save unknown provider type: %v", err)
	}

	// One flagged track of two is no majority.
	scanUnderRoot(t, s, root, 6, map[string]ffprobe.FormatTags{
		"Pure Dance/01.mp3": {Title: "One", Artist: "Singer Alpha", AlbumArtist: variousArtists, Album: "Pure Dance", Compilation: "1"},
		"Pure Dance/02.mp3": {Title: "Two", Artist: "Singer Beta", AlbumArtist: variousArtists, Album: "Pure Dance"},
	})
	if albumType() != "album" {
		t.Fatalf("album type without a flag majority = %q, want the provider's album, kept past an unknown type", albumType())
	}

	// Apple's type wins over MusicBrainz's, which wins over Spotify's.
	err = s.Queries.SaveMusicAlbumSpotify(ctx, database.SaveMusicAlbumSpotifyParams{AlbumID: albumID, AlbumType: sql.NullString{String: "single", Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Queries.SaveMusicAlbumMusicBrainz(ctx, database.SaveMusicAlbumMusicBrainzParams{AlbumID: albumID, AlbumType: sql.NullString{String: "compilation", Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		change, want string
	}{
		{"", "album"},
		{"UPDATE music_album_metadata SET apple_album_type = NULL WHERE album_id = ?", "compilation"},
		{"UPDATE music_album_metadata SET musicbrainz_album_type = NULL WHERE album_id = ?", "single"},
		{"UPDATE music_album_metadata SET spotify_album_type = NULL WHERE album_id = ?", ""},
	} {
		if step.change != "" {
			_, err = s.tx.DB.Exec(step.change, albumID)
			if err != nil {
				t.Fatal(err)
			}
		}
		err = reconcileAlbum(ctx, s.Queries, albumID)
		if err != nil {
			t.Fatalf("reconcile album: %v", err)
		}
		if albumType() != step.want {
			t.Fatalf("album type after %q = %q, want %q", step.change, albumType(), step.want)
		}
	}
}

// An owner whose match is fixed on Spotify holds no MusicBrainz match, so a
// merge does not give it the redundant album's.
func TestMergeIntoASpotifyFixedAlbumLeavesMusicBrainzBehind(t *testing.T) {
	s := setupMusicScanner(t)
	ctx := context.Background()
	root := t.TempDir()
	scanUnderRoot(t, s, root, 5, map[string]ffprobe.FormatTags{
		"A/01.mp3": {Title: "One", Artist: "Artist", Album: "Owner"},
		"B/01.mp3": {Title: "Two", Artist: "Artist", Album: "Redundant"},
	})
	ids := map[string]int64{}
	for _, title := range []string{"Owner", "Redundant"} {
		var id int64
		err := s.tx.DB.QueryRow("SELECT id FROM albums WHERE title=?", title).Scan(&id)
		if err != nil {
			t.Fatalf("read %s: %v", title, err)
		}
		ids[title] = id
	}
	_, err := s.tx.DB.Exec(`UPDATE albums SET match_locked='spotify' WHERE id=?;
		INSERT INTO music_album_metadata(album_id, musicbrainz_release_id, musicbrainz_release_group_id, musicbrainz_date)
		VALUES (?, 'old-release', 'old-group', '1999-01-01')
		ON CONFLICT(album_id) DO UPDATE SET musicbrainz_release_id='old-release', musicbrainz_release_group_id='old-group', musicbrainz_date='1999-01-01'`,
		ids["Owner"], ids["Redundant"])
	if err != nil {
		t.Fatal(err)
	}
	err = s.mergeMusicAlbum(ctx, s.Queries, newMusicScanContext(nil), ids["Redundant"], ids["Owner"])
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	var release, group, date sql.NullString
	err = s.tx.DB.QueryRow(`SELECT m.musicbrainz_release_id, m.musicbrainz_release_group_id, m.musicbrainz_date
		FROM albums a LEFT JOIN music_album_metadata m ON m.album_id=a.id WHERE a.id=?`, ids["Owner"]).Scan(&release, &group, &date)
	if err != nil {
		t.Fatal(err)
	}
	if release.Valid || group.Valid || date.Valid {
		t.Fatalf("owner took release %v group %v date %v, want no MusicBrainz values", release, group, date)
	}
}

// A merge keeps the owner's provider type, or takes the redundant album's
// when the owner has none.
func TestMergeMusicAlbumCarriesTheProviderAlbumType(t *testing.T) {
	s := setupMusicScanner(t)
	ctx := context.Background()
	root := t.TempDir()
	scanUnderRoot(t, s, root, 5, map[string]ffprobe.FormatTags{
		"A/01.mp3": {Title: "One", Artist: "Artist", Album: "Owner"},
		"B/01.mp3": {Title: "Two", Artist: "Artist", Album: "Redundant"},
	})
	ids := map[string]int64{}
	for _, title := range []string{"Owner", "Redundant"} {
		var id int64
		err := s.tx.DB.QueryRow("SELECT id FROM albums WHERE title=?", title).Scan(&id)
		if err != nil {
			t.Fatalf("read %s: %v", title, err)
		}
		ids[title] = id
	}
	err := saveAppleAlbum(ctx, s.Queries, ids["Redundant"], "single", 0)
	if err != nil {
		t.Fatalf("save provider type: %v", err)
	}
	err = s.mergeMusicAlbum(ctx, s.Queries, newMusicScanContext(nil), ids["Redundant"], ids["Owner"])
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	var albumType sql.NullString
	err = s.tx.DB.QueryRow("SELECT album_type FROM albums WHERE id=?", ids["Owner"]).Scan(&albumType)
	if err != nil {
		t.Fatalf("read owner: %v", err)
	}
	if albumType.String != "single" {
		t.Fatalf("owner album type = %#v, want the redundant album's single", albumType)
	}
}

// A second marker in a featured part features an artist of its own, so no
// name is dropped or left inside another credit.
func TestResolveTrackFileKeepsEveryNameOfAFeaturedPart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "track.mp3")
	s := setupMusicScanner(t)
	s.Ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		path: testMusicMetadataWithTags(ffprobe.FormatTags{Title: "One", Artist: "Lead feat. Gamma Delta, Epsilon Zeta feat. Omega Psi"}),
	})
	resolved, err := s.resolveTrackFile(context.Background(), "", scanner.ScanFile{Path: path, Ext: "mp3", Size: 1}, itunes.CatalogIDs{})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	names := make([]string, 0, len(resolved.musicians))
	for _, musician := range resolved.musicians {
		names = append(names, musician.name)
	}
	want := []string{"Lead", "Gamma Delta", "Epsilon Zeta", "Omega Psi"}
	if !slices.Equal(names, want) {
		t.Fatalf("credits = %q, want %q", names, want)
	}
}

// A file directly in a library root named like a disc folder takes no disc
// number from it.
func TestResolveTrackFileTakesNoDiscFromTheLibraryRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "CD2")
	path := filepath.Join(root, "track.mp3")
	s := setupMusicScanner(t)
	s.Ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		path: testMusicMetadataWithTags(ffprobe.FormatTags{Title: "One", Artist: "Lead", Album: "Album", Track: "1"}),
	})
	resolved, err := s.resolveTrackFile(context.Background(), root, scanner.ScanFile{Path: path, Ext: "mp3", Size: 1}, itunes.CatalogIDs{})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if resolved.params.Disc != 0 || resolved.pathDependent {
		t.Fatalf("disc = %d, path dependent = %v, want no disc from the root", resolved.params.Disc, resolved.pathDependent)
	}
}

// A no-break space beside "feat." or "&" separates names as a space does.
func TestResolveTrackFileReadsNoBreakSpacesAsSpaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "track.mp3")
	s := setupMusicScanner(t)
	s.Ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		path: testMusicMetadataWithTags(ffprobe.FormatTags{Title: "One", Artist: "Juanes\u00a0feat.\u00a0Nelly Furtado, Alpha Beta\u00a0&\u00a0Gamma Delta", AlbumArtist: "Juanes"}),
	})
	resolved, err := s.resolveTrackFile(context.Background(), "", scanner.ScanFile{Path: path, Ext: "mp3", Size: 1}, itunes.CatalogIDs{})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	names := make([]string, 0, len(resolved.musicians))
	for _, musician := range resolved.musicians {
		names = append(names, musician.name)
	}
	want := []string{"Juanes", "Nelly Furtado", "Alpha Beta", "Gamma Delta"}
	if !slices.Equal(names, want) {
		t.Fatalf("credits = %q, want %q", names, want)
	}
}

// A folder name with a no-break space fills an untagged file's credits as
// the same name in a tag does, so the two files share their artist and album.
func TestScanReadsNoBreakSpacesInFolderNamesAsSpaces(t *testing.T) {
	s := setupMusicScanner(t)
	root := t.TempDir()
	scanUnderRoot(t, s, root, 5, map[string]ffprobe.FormatTags{
		"Nelly\u00a0Furtado/Folklore/01 Tagged.mp3":   {Title: "Tagged", Artist: "Nelly\u00a0Furtado", Album: "Folklore", Track: "1"},
		"Nelly\u00a0Furtado/Folklore/02 Untagged.mp3": {},
	})
	musicians := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musicians")
	albums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums")
	named := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musicians WHERE name='Nelly Furtado'")
	if musicians != 1 || albums != 1 || named != 1 {
		t.Fatalf("musicians=%d albums=%d plain-named=%d, want one artist named with a space and one album", musicians, albums, named)
	}
}

// A Various Artists folder spelled with a no-break space is a compilation
// folder too.
func TestScanReadsAVariousArtistsFolderWithANoBreakSpace(t *testing.T) {
	s := setupMusicScanner(t)
	root := t.TempDir()
	scanUnderRoot(t, s, root, 5, map[string]ffprobe.FormatTags{
		"Various Artists/Mix/01 Alpha - One.mp3":     {},
		"Various\u00a0Artists/Mix/02 Beta - Two.mp3": {},
	})
	var albums int
	var albumType, musician sql.NullString
	err := s.tx.DB.QueryRow(`SELECT count(*), MAX(album_type), MAX(musician) FROM albums`).Scan(&albums, &albumType, &musician)
	if err != nil {
		t.Fatal(err)
	}
	if albums != 1 || albumType.String != "compilation" || musician.String != variousArtists {
		t.Fatalf("albums=%d type=%v artist=%v, want one Various Artists compilation", albums, albumType, musician)
	}
	artists := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musicians WHERE name IN ('Alpha', 'Beta')")
	if artists != 2 {
		t.Fatalf("credited artists = %d, want each file's artist from its name", artists)
	}
}

// ffprobe joins a repeated Vorbis comment with ';': each ARTIST is a credit
// with its own sort name and id, the ALBUMARTIST values name one album artist
// and each GENRE is a genre. Any other container shows one value, whose ';'
// is its own.
func TestScanSplitsRepeatedVorbisComments(t *testing.T) {
	s := setupMusicScanner(t)
	root := t.TempDir()
	alpha, beta := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	scanUnderRoot(t, s, root, 5, map[string]ffprobe.FormatTags{
		"Duo/Together/01 Both.flac": {
			Title: "Both", Artist: "Alpha Stone;Beta Rivers", SortArtist: "Stone, Alpha;Rivers, Beta", AlbumArtist: "Alpha Stone;Beta Rivers",
			Album: "Together", Track: "1", Genre: "Rock;Pop", MusicBrainzArtistID: alpha + ";" + beta,
		},
		"Duo/Together/02 Three.opus": {
			Title: "Three", Artist: "Alpha Stone; Beta Rivers;Gamma Lake", AlbumArtist: "Alpha Stone;Beta Rivers", Album: "Together", Track: "2", Genre: "Rock",
		},
		"Duo/Together/03 Listed.flac": {
			Title: "Listed", Artist: "Alpha Stone;Beta Rivers", Artists: "Gamma Lake;Alpha Stone", AlbumArtist: "Alpha Stone;Beta Rivers", Album: "Together", Track: "3",
		},
		"Duo/Together/04 Blank.flac": {
			Title: "Blank", Artist: "Alpha Stone;;Beta Rivers", AlbumArtist: ";Alpha Stone;Beta Rivers", Album: "Together", Track: "4", Genre: ";",
			MusicBrainzArtistID: alpha + ";" + beta,
		},
		"Other/One Value/01 Kept.mp3": {Title: "Kept", Artist: "Delta;Echo", AlbumArtist: "Delta;Echo", Album: "One Value", Track: "1", Genre: "Soul;Funk"},
		// A sort name that holds " & " stays its artist's.
		"Country/Duets/01 Pair.flac": {
			Title: "Pair", Artist: "Brooks & Dunn;Reba McEntire", SortArtist: "Brooks & Dunn;McEntire, Reba", AlbumArtist: "Reba McEntire", Album: "Duets", Track: "1",
		},
		// Sort names that are not one per credit are left out.
		"Country/Duets/02 Short.flac": {
			Title: "Short", Artist: "Kix Brooks;Ronnie Dunn;Reba McEntire", SortArtist: "Brooks, Kix;Dunn, Ronnie", AlbumArtist: "Reba McEntire", Album: "Duets", Track: "2",
		},
	})

	got := structureTracks(t, s, root)
	want := map[string]structureTrack{
		"Duo/Together/01 Both.flac":   {title: "Both", album: "Together", albumArtist: "Alpha Stone & Beta Rivers", index: 1, credits: "Alpha Stone|Beta Rivers"},
		"Duo/Together/02 Three.opus":  {title: "Three", album: "Together", albumArtist: "Alpha Stone & Beta Rivers", index: 2, credits: "Alpha Stone|Beta Rivers|Gamma Lake"},
		"Duo/Together/03 Listed.flac": {title: "Listed", album: "Together", albumArtist: "Alpha Stone & Beta Rivers", index: 3, credits: "Alpha Stone|Gamma Lake"},
		"Duo/Together/04 Blank.flac":  {title: "Blank", album: "Together", albumArtist: "Alpha Stone & Beta Rivers", index: 4, credits: "Alpha Stone|Beta Rivers"},
		"Other/One Value/01 Kept.mp3": {title: "Kept", album: "One Value", albumArtist: "Delta;Echo", index: 1, credits: "Delta;Echo"},
	}
	for path, track := range want {
		if got[path] != track {
			t.Errorf("%s = %+v, want %+v", path, got[path], track)
		}
	}

	var artists, genres string
	err := s.tx.DB.QueryRow(`SELECT group_concat(name || '=' || sort_name || '=' || COALESCE(musicbrainz_id, ''), '|') FROM (SELECT * FROM musicians ORDER BY name)`).Scan(&artists)
	if err != nil {
		t.Fatal(err)
	}
	// The ids of the file with a blank ARTIST are not paired: one vote each
	// from the first file gives the two artists theirs.
	wantArtists := "Alpha Stone=Stone, Alpha=" + alpha + "|Beta Rivers=Rivers, Beta=" + beta + "|Brooks & Dunn=Brooks & Dunn=|Delta;Echo=Delta;Echo=|Gamma Lake=Gamma Lake=" +
		"|Kix Brooks=Kix Brooks=|Reba McEntire=McEntire, Reba=|Ronnie Dunn=Ronnie Dunn="
	if artists != wantArtists {
		t.Errorf("artists = %s, want %s", artists, wantArtists)
	}
	err = s.tx.DB.QueryRow(`SELECT group_concat(file_name || '=' || tags, '|') FROM (SELECT t.file_name,
		(SELECT group_concat(tag, ',') FROM (SELECT g.tag FROM track_genres tg JOIN genres g ON g.id=tg.genre_id WHERE tg.track_id=t.id ORDER BY g.tag)) AS tags
		FROM tracks t ORDER BY t.file_name)`).Scan(&genres)
	if err != nil {
		t.Fatal(err)
	}
	wantGenres := "01 Both.flac=Pop,Rock|01 Kept.mp3=Soul;Funk|02 Three.opus=Rock"
	if genres != wantGenres {
		t.Errorf("genres = %s, want %s", genres, wantGenres)
	}
}

// A rescan drops the genres a file no longer names and keeps the rest.
func TestRescanReplacesATracksGenres(t *testing.T) {
	s := setupMusicScanner(t)
	root := t.TempDir()
	tags := ffprobe.FormatTags{Title: "Song", Artist: "Band", Album: "Album", Track: "1", Genre: "Rock;Pop;Soul"}
	scanUnderRoot(t, s, root, 5, map[string]ffprobe.FormatTags{"Band/Album/01 Song.flac": tags})
	tags.Genre = "Pop;Jazz"
	scanUnderRoot(t, s, root, 6, map[string]ffprobe.FormatTags{"Band/Album/01 Song.flac": tags})

	var genres string
	err := s.tx.DB.QueryRow(`SELECT group_concat(tag, ',') FROM (SELECT g.tag FROM track_genres tg JOIN genres g ON g.id=tg.genre_id ORDER BY g.tag)`).Scan(&genres)
	if err != nil {
		t.Fatal(err)
	}
	if genres != "Jazz,Pop" {
		t.Fatalf("genres = %s, want Jazz,Pop", genres)
	}
	err = s.tx.DB.QueryRow(`SELECT group_concat(tag, ',') FROM (SELECT g.tag FROM album_genres ag JOIN genres g ON g.id=ag.genre_id ORDER BY g.tag)`).Scan(&genres)
	if err != nil {
		t.Fatal(err)
	}
	if genres != "Jazz,Pop" {
		t.Fatalf("album genres = %s, want Jazz,Pop", genres)
	}
}
