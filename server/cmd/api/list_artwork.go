package main

import (
	"database/sql"
	"encoding/json"
	"slices"
)

const maxPlaylistArtwork = 4

// The result is never nil, so a response carries [].
func decodeImageList(raw string) ([]string, error) {
	images := []string{}

	err := json.Unmarshal([]byte(raw), &images)
	if err != nil {
		return nil, err
	}

	return images, nil
}

// Each genre gets the candidate the fewest other genres took (earliest on a
// tie), so tiles differ where the library allows and share evenly where not.
// Genres with the fewest candidates choose first: a one-movie genre has nothing
// else to show.
func pickGenreBackdrops(candidates [][]string) []sql.NullString {
	picked := make([]sql.NullString, len(candidates))
	timesTaken := make(map[string]int, len(candidates))

	scarcestFirst := make([]int, len(candidates))
	for i := range candidates {
		scarcestFirst[i] = i
	}
	slices.SortStableFunc(scarcestFirst, func(a, b int) int {
		return len(candidates[a]) - len(candidates[b])
	})

	for _, i := range scarcestFirst {
		images := candidates[i]
		if len(images) == 0 {
			continue
		}

		choice := images[0]
		for _, image := range images {
			isLessUsed := timesTaken[image] < timesTaken[choice]
			if isLessUsed {
				choice = image
			}
		}

		timesTaken[choice]++
		picked[i] = sql.NullString{String: choice, Valid: true}
	}

	return picked
}

// Keeps the first limit different images: a playlist opening with several
// tracks of one album shows that cover once.
func distinctImages(images []string, limit int) []string {
	distinct := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)

	for _, image := range images {
		isFull := len(distinct) == limit
		if isFull {
			break
		}

		_, isSeen := seen[image]
		if isSeen {
			continue
		}

		seen[image] = struct{}{}
		distinct = append(distinct, image)
	}

	return distinct
}
