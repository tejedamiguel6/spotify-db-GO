package models

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"example.com/spotifydb/internal/repository"
	"example.com/spotifydb/internal/services"
	"example.com/spotifydb/internal/utils"
)

// RecentlyLikedTracks represents a track from the recently_liked table
type RecentlyLikedTracks struct {
	ID                        int       `json:"id"`
	SpotifyID                 string    `json:"spotify_song_id"`
	TrackName                 string    `json:"track_name"`
	TrackPopularity           *int      `json:"track_popularity"`
	AlbumName                 *string   `json:"album_name"`
	AlbumType                 *string   `json:"album_type"`
	AlbumCoverURL             *string   `json:"album_cover_url"`
	AlbumReleaseDate          *string   `json:"album_release_date"`
	AlbumReleaseDatePrecision *string   `json:"album_release_date_precision"`
	ArtistName                *string   `json:"artist_name"`
	ArtistID                  *string   `json:"artist_id"`
	ArtistHref                *string   `json:"artist_href"`
	ArtistURI                 *string   `json:"artist_uri"`
	AlbumTotalTracks          *int      `json:"album_total_tracks"`
	AlbumCoverWidth           *int      `json:"album_cover_width"`
	AlbumCoverHeight          *int      `json:"album_cover_height"`
	Genre                     *string   `json:"genre"`
	AddedAt                   time.Time `json:"added_at"`
}

// Cron writes one row per item; no touch on tracks_on_repeat
func InsertRecentlyPlayed(
	spotifyID, name, artist, album string, albumCoverURL string, genre string,
	durationMs int, playedAt time.Time,
) error {

	_, err := repository.Pool.Exec(context.Background(), `
		INSERT INTO recently_played
		      (spotify_song_id, track_name, artist_name, album_name, album_cover_url, genre,
		       duration_ms, played_at, source)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT DO NOTHING`,
		spotifyID, name, artist, album, albumCoverURL, genre, durationMs, playedAt, "cron")
	return err
}

// inserts into DATABSE Recently LIKED table
func InsertRecentlyLiked(
	spotifyID, trackName, trackPopularity, albumName,
	albumType, albumCoverURL, albumReleaseDate, albumReleaseDatePrecision,
	artistName, artistID, href, artistURI string,
	albumTotalTracks, width, height int,
	addedAt time.Time,
) error {

	query := `
		INSERT INTO recently_liked (
			spotify_song_id,
			track_name,
			track_popularity,
			album_name,
			album_type,
			album_cover_url,
			album_release_date,
			album_release_date_precision,
			artist_name,
			artist_id,
			artist_href,
			artist_uri,
			album_total_tracks,
			album_cover_width,
			album_cover_height,
			added_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, 
			$8, $9, $10, $11, $12, $13, $14, $15, $16
		);
	`

	_, err := repository.Pool.Exec(
		context.Background(), query,
		spotifyID,
		trackName,
		trackPopularity,
		albumName,
		albumType,
		albumCoverURL,
		albumReleaseDate,
		albumReleaseDatePrecision,
		artistName,
		artistID,
		href,
		artistURI,
		albumTotalTracks,
		width,
		height,
		addedAt,
	)

	if err != nil {
		fmt.Printf("InsertRecentlyLiked error: %v\n", err)
	}

	return err

}

// backfilling
func BackfillMissingTrackData(accessToken string) error {
	rows, err := repository.Pool.Query(context.Background(), `
	SELECT DISTINCT spotify_song_id
	FROM recently_played
	WHERE album_cover_url IS NULL OR genre IS NULL
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var trackID string
		if err := rows.Scan(&trackID); err != nil { //will need a syntax explanation
			continue
		}

		track, err := services.GetTrack(trackID, accessToken)

		if err != nil {
			log.Printf("error getting track id")
			continue
		}

		artistID := track.Artists[0].ID
		artist, err := services.GetArtistById(artistID, accessToken)
		if err != nil {
			log.Printf("Error fetching artist %s: %v", artistID, err)
			continue
		}

		coverURL := ""
		if len(track.Album.Images) > 0 {
			coverURL = track.Album.Images[0].URL
		}
		genre := strings.Join(artist.Genres, ", ")

		_, err = repository.Pool.Exec(context.Background(), `
			UPDATE recently_played
			SET album_cover_url = $1, genre = $2
			WHERE spotify_song_id = $3
		`, coverURL, genre, trackID)
		if err != nil {
			log.Printf("Failed to update %s: %v", trackID, err)
		}
	}

	return nil

}

// BackfillDuration fetches duration_ms from Spotify for tracks missing it
func BackfillDuration(accessToken string, rateLimiter *utils.RateLimiter) (int, error) {
	// First collect all track IDs so we know the total
	rows, err := repository.Pool.Query(context.Background(), `
		SELECT DISTINCT spotify_song_id
		FROM recently_played
		WHERE duration_ms IS NULL OR duration_ms = 0
	`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var trackIDs []string
	for rows.Next() {
		var trackID string
		if err := rows.Scan(&trackID); err != nil {
			continue
		}
		trackIDs = append(trackIDs, trackID)
	}
	rows.Close()

	total := len(trackIDs)
	if total == 0 {
		log.Println("BackfillDuration: no tracks need backfilling")
		return 0, nil
	}
	log.Printf("BackfillDuration: starting backfill for %d unique tracks", total)

	updated := 0
	failed := 0
	for i, trackID := range trackIDs {
		// Rate limit protection
		rateLimiter.Wait()

		track, err := services.GetTrack(accessToken, trackID)
		if err != nil {
			if utils.IsRateLimitError(err) {
				// Wait and retry once on rate limit
				waitTime := rateLimiter.HandleRateLimit("", 0)
				time.Sleep(waitTime)
				rateLimiter.Wait()
				track, err = services.GetTrack(accessToken, trackID)
			}
			if err != nil {
				log.Printf("BackfillDuration: error fetching track %s: %v", trackID, err)
				failed++
				continue
			}
		}

		if track.DurationMs == 0 {
			continue
		}

		_, err = repository.Pool.Exec(context.Background(), `
			UPDATE recently_played
			SET duration_ms = $1
			WHERE spotify_song_id = $2
		`, track.DurationMs, trackID)
		if err != nil {
			log.Printf("BackfillDuration: failed to update %s: %v", trackID, err)
			failed++
			continue
		}
		updated++

		// Progress log every 50 tracks
		if (i+1)%50 == 0 || i+1 == total {
			log.Printf("BackfillDuration: progress %d/%d (updated: %d, failed: %d)", i+1, total, updated, failed)
		}
	}

	log.Printf("BackfillDuration: complete — updated: %d, failed: %d, total: %d", updated, failed, total)
	return updated, nil
}

// CollectRecentlyLiked returns one page of liked tracks, newest first, plus
// the total number of rows in the table.
//
// It used to return the whole table (8000+ rows, about 5 MB of JSON) on
// every call. LIMIT/OFFSET keeps the work small: with the index on
// added_at DESC, Postgres reads only the rows it returns (plus the skipped
// offset rows).
//
// "id DESC" is a tie-breaker. Without it, two tracks liked in the same
// second could swap places between two requests, and a client paging with
// offset would see one twice and miss the other.
//
// It also used to return an empty list when the query failed, which looked
// the same as "no liked tracks". It now returns the error, so the handler
// can answer 500 and never caches a failure as if it were data.
func CollectRecentlyLiked(ctx context.Context, limit, offset int) ([]RecentlyLikedTracks, int, error) {
	var total int
	if err := repository.Pool.QueryRow(ctx, "SELECT COUNT(*) FROM recently_liked").Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count recently_liked: %w", err)
	}

	query := `
		SELECT id, spotify_song_id, track_name, track_popularity,
			album_name, album_type, album_cover_url,
			album_release_date, album_release_date_precision,
			artist_name, artist_id, artist_href, artist_uri,
			album_total_tracks, album_cover_width, album_cover_height,
			genre, added_at
		FROM recently_liked
		ORDER BY added_at DESC, id DESC
		LIMIT $1 OFFSET $2
	`

	rows, err := repository.Pool.Query(ctx, query, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("query recently_liked: %w", err)
	}
	defer rows.Close()

	// make(…, 0, …) instead of "var tracks []…": an empty page then becomes
	// [] in the JSON, not null.
	tracks := make([]RecentlyLikedTracks, 0, limit)
	for rows.Next() {
		var track RecentlyLikedTracks
		err := rows.Scan(
			&track.ID, &track.SpotifyID, &track.TrackName, &track.TrackPopularity,
			&track.AlbumName, &track.AlbumType, &track.AlbumCoverURL,
			&track.AlbumReleaseDate, &track.AlbumReleaseDatePrecision,
			&track.ArtistName, &track.ArtistID, &track.ArtistHref, &track.ArtistURI,
			&track.AlbumTotalTracks, &track.AlbumCoverWidth, &track.AlbumCoverHeight,
			&track.Genre, &track.AddedAt,
		)
		if err != nil {
			fmt.Printf("❌ Error scanning recently_liked row: %v\n", err)
			continue
		}
		tracks = append(tracks, track)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("read recently_liked rows: %w", err)
	}

	return tracks, total, nil
}

// CollectLikedGenreValues returns every distinct value of the genre column
// in recently_liked, ordered by the newest liked track that has it.
//
// One value is the genre text of one track and can hold several genres,
// e.g. "darkwave, post-punk, gothic rock". Splitting those into single
// genres is done by the caller (handlers.splitGenres).
//
// GROUP BY makes Postgres send each distinct text once, a few hundred short
// strings, instead of one per liked track (8000+).
func CollectLikedGenreValues(ctx context.Context) ([]string, error) {
	query := `
		SELECT genre
		FROM recently_liked
		WHERE genre IS NOT NULL AND genre <> ''
		GROUP BY genre
		ORDER BY MAX(added_at) DESC, genre
	`

	rows, err := repository.Pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query liked genres: %w", err)
	}
	defer rows.Close()

	values := make([]string, 0, 512)
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, fmt.Errorf("scan liked genre: %w", err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read liked genres: %w", err)
	}

	return values, nil
}
