package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/DigitalIndependence/models"
	"github.com/dhowden/tag"
	"github.com/kelseyhightower/envconfig"
	uuid "github.com/satori/go.uuid"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"gopkg.in/mgo.v2/bson"
)

type Config struct {
	DatabaseURL      string `envconfig:"DATABASE_URL" required:"true"`
	DatabaseName     string `envconfig:"DATABASE_NAME" required:"true"`
	CollectionName   string `envconfig:"COLLECTION_NAME" required:"true"`
	MusicLibraryPath string `envconfig:"MUSIC_LIBRARY_PATH" required:"true"`
	Reindex          bool   `envconfig:"REINDEX" default:"false"`
}

func NewConfig() (*Config, error) {
	cfg := new(Config)
	err := envconfig.Process("", cfg)
	if err != nil {
		return nil, err
	}

	return cfg, nil
}

var audioExtensions = map[string]bool{
	".mp3":  true,
	".wav":  true,
	".flac": true,
	".aac":  true,
	".ogg":  true,
	".m4a":  true,
}

var filePattern = regexp.MustCompile(`^(.+)\s*-\s*(.+)\.(mp3|wav|flac|aac|ogg|m4a)$`)

func scanDirectory(root string, collection *mongo.Collection) error {

	existingSongs, err := loadAllExistingIndexedSongs(context.TODO(), collection)
	if err != nil {
		log.Fatalf("Failed to load existing indexed songs: %v", err)
	}

	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			fmt.Println("error walking")
			return nil
		}

		// Check if the song already exists in the database
		if _, exists := existingSongs[path]; exists {
			return nil
		}

		ext := strings.ToLower(filepath.Ext(info.Name()))
		if !audioExtensions[ext] {
			return nil
		}

		file, openErr := os.Open(path)
		if openErr != nil {
			log.Printf("Failed to open file: %s (%v)", path, openErr)
			return nil
		}
		defer file.Close()

		metadata, metaErr := tag.ReadFrom(file)
		if metaErr != nil {
			log.Printf("Metadata read error on %s: %v", path, metaErr)
			return err
		}

		title := metadata.Title()
		artist := metadata.Artist()
		var result string

		for _, c := range artist {
			if !unicode.IsPrint(c) {
				continue
			}
			result += string(c)
		}

		result = strings.Replace(result, "data", ", ", -1)

		artist = string(result)
		album := metadata.Album()
		genre := metadata.Genre()

		// Fallback to filename if needed
		if title == "" || artist == "" {
			base := filepath.Base(info.Name())
			match := filePattern.FindStringSubmatch(base)
			if match != nil {
				artist = strings.TrimSpace(match[1])
				title = strings.TrimSpace(match[2])
			}
		}

		if artist == "" && title == "" {
			log.Printf("Skipping file with no identifiable title/artist: %s", path)
			return nil
		}

		id := uuid.NewV4()

		rawMetadata := metadata.Raw()

		// removing pic from metadata
		delete(rawMetadata, "APIC")

		songEntry := models.MusicFile{
			ID:        id.String(),
			Title:     strings.ToLower(title),
			Artist:    strings.ToLower(artist),
			Album:     strings.ToLower(album),
			Genre:     strings.ToLower(genre),
			Path:      path,
			CreatedAt: time.Now().Unix(),
			MetaData:  metadata.Raw(),
		}

		_, insertErr := collection.InsertOne(context.TODO(), songEntry)
		if insertErr != nil {
			log.Printf("Insert failed: %s (%v)", path, insertErr)
		} else {
			log.Printf("Inserted: %s - %s", artist, title)
		}

		return nil
	})
}

func loadAllExistingIndexedSongs(ctx context.Context, collection *mongo.Collection) (map[string]struct{}, error) {
	existingSongs := make(map[string]struct{})

	cursor, err := collection.Find(ctx, bson.M{}, options.Find().SetProjection(bson.M{"path": 1}))
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)

	for cursor.Next(ctx) {
		var song models.MusicFile
		if err := cursor.Decode(&song); err != nil {
			return nil, err
		}
		existingSongs[song.Path] = struct{}{}
	}

	if err := cursor.Err(); err != nil {
		return nil, err
	}

	return existingSongs, nil

}

func main() {

	cfg, err := NewConfig()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	clientOptions := options.Client().ApplyURI(cfg.DatabaseURL)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := mongo.Connect(ctx, clientOptions)
	if err != nil {
		log.Fatal("Failed to connect to MongoDB:", err)
	}
	defer client.Disconnect(ctx)

	collection := client.Database(cfg.DatabaseName).Collection(cfg.CollectionName)

	// check if indexation needed
	status := &models.IndexStatus{}
	if err := client.Database(cfg.DatabaseName).Collection("index-status").FindOne(ctx, bson.M{}).Decode(&status); err != nil {
		log.Fatal("Failed to find index status:", err)
	}

	if status.LastIndexed > status.LastUpdated && !cfg.Reindex {
		log.Println("Indexation not needed")
		return
	}

	if cfg.Reindex {
		log.Println("Reindexing enabled, clearing collection")
		if err := collection.Drop(ctx); err != nil {
			log.Fatal("Failed to drop collection:", err)
		}
	}

	status.LastIndexed = time.Now().UTC().Unix()
	if _, err := client.Database(cfg.DatabaseName).Collection("index-status").UpdateOne(ctx, bson.M{}, bson.M{"$set": status}); err != nil {
		log.Fatal("Failed to update index status:", err)
	}

	// Update this to the path you want to scan

	fmt.Printf("Scanning directory: %s\n", cfg.MusicLibraryPath)
	err = scanDirectory(cfg.MusicLibraryPath, collection)
	if err != nil {
		log.Fatalf("Error scanning directory: %v", err)
	}

	fmt.Println("Scan complete.")
}
