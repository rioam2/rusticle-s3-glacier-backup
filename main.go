// Command rusticle runs the Rusticle service, or checks a running one with "rusticle healthcheck".
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

func main() {
	listen := flag.String("listen", ":8080", "address to serve the UI and API on")
	configDir := flag.String("config", "/config", "folder that holds the database, the encryption key and rustic's cache")
	sourceDir := flag.String("source", "/source", "folder that holds the folders to back up")
	rustic := flag.String("rustic", "rustic", "rustic binary to use")
	keyFile := flag.String("key-file", "", "file with the encryption key, such as a Docker secret; without it, Rusticle makes encryption.key in the config folder")
	proxies := flag.String("trusted-proxies", "", "addresses or networks of your reverse proxies, separated by commas")
	awsEndpoint := flag.String("aws-endpoint", "", "address of a test server to use instead of AWS")
	flag.Parse()

	trusted, err := service.ParseProxies(*proxies)
	if err != nil {
		log.Fatalf("-trusted-proxies: %v", err)
	}
	switch flag.Arg(0) {
	case "":
		install, nameErr := os.Hostname()
		if nameErr != nil {
			log.Fatal(nameErr)
		}
		err = serve(service.Options{
			Listen: *listen, ConfigDir: *configDir, SourceDir: filepath.Clean(*sourceDir), Rustic: *rustic, KeyFile: *keyFile, TrustedProxies: trusted, AWSEndpoint: *awsEndpoint, Install: install,
			Now: time.Now, Log: log.Default(),
		})
	case "healthcheck":
		err = healthcheck(*listen)
	default:
		err = fmt.Errorf("unknown command %q", flag.Arg(0))
	}
	if err != nil {
		log.Fatal(err)
	}
}

func serve(o service.Options) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := service.Start(ctx, o)
	if err != nil {
		return fmt.Errorf("could not start: %w", err)
	}
	log.Printf("Rusticle is listening on %s", s.Addr())
	<-ctx.Done()
	return s.Close()
}

// healthcheck exists because the image has no shell or curl.
func healthcheck(listen string) error {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 5 * time.Second}
	res, err := client.Get("http://localhost:" + port + "/api/health")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return fmt.Errorf("%s: %s", res.Status, body)
	}
	return nil
}
