// Command rusticle runs the Rusticle service. "rusticle healthcheck" checks a running one, and "rusticle
// reset-password" replaces a forgotten admin password.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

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
			Listen: *listen, ConfigDir: *configDir, SourceDir: filepath.Clean(*sourceDir), Rustic: *rustic, KeyFile: *keyFile, TrustedProxies: trusted, AWSEndpoint: *awsEndpoint, Install: install, Container: service.OwnContainer(),
			Now: time.Now, Log: log.Default(),
		})
	case "healthcheck":
		err = healthcheck(*listen)
	case "reset-password":
		if err = resetPassword(*configDir, flag.NArg() > 1); err != nil {
			err = fmt.Errorf("the admin password was not changed: %w", err)
		}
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

// resetPassword asks for the new password in a terminal. Without one, it reads a line, such as from a pipe.
func resetPassword(configDir string, inCommand bool) error {
	if inCommand {
		return errors.New("don't make the password part of the command, where others can read it; leave it out, and Rusticle asks for it")
	}
	var password string
	if stdin := int(os.Stdin.Fd()); term.IsTerminal(stdin) {
		ask := func(prompt string) (string, error) {
			fmt.Fprint(os.Stderr, prompt)
			typed, err := term.ReadPassword(stdin)
			fmt.Fprintln(os.Stderr)
			return string(typed), err
		}
		var err error
		if password, err = ask("New admin password, which is not shown: "); err != nil {
			return err
		}
		repeated, err := ask("Repeat it: ")
		if err != nil {
			return err
		}
		if repeated != password {
			return errors.New("the two passwords differ")
		}
	} else {
		line, err := bufio.NewReader(io.LimitReader(os.Stdin, 4096)).ReadString('\n')
		if err != nil && err != io.EOF {
			return err
		}
		if password = strings.TrimRight(line, "\r\n"); password == "" {
			return errors.New("there is no terminal to ask for it; use \"docker exec -it\", or send it as one line to \"docker exec -i\"")
		}
	}
	if err := service.ResetPassword(configDir, password); err != nil {
		return err
	}
	fmt.Println("The admin password was changed, and every browser is signed out.")
	return nil
}
