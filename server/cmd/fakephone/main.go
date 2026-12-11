// Comando fakephone: teléfono simulado para probar el servidor sin un Android.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/aprendomx/smsgate/server/internal/fakephone"
)

func main() {
	url := flag.String("url", "http://127.0.0.1:8080", "URL del servidor")
	token := flag.String("token", os.Getenv("FAKEPHONE_TOKEN"), "token del teléfono (o FAKEPHONE_TOKEN)")
	polling := flag.Bool("poll", false, "usa long-polling en lugar de WebSocket")
	reorder := flag.Bool("reorder", false, "reporta delivered antes que sent")
	drop := flag.Int("drop-acks", 0, "omite los primeros N acks")
	cut := flag.Duration("disconnect-every", 0, "corta la conexión cada cierto tiempo, por ejemplo 10s")
	flag.Parse()
	if *token == "" {
		fmt.Fprintln(os.Stderr, "falta -token")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	p := fakephone.New(fakephone.Options{
		URL: *url, Token: *token, Polling: *polling, Reorder: *reorder,
		Log: func(f string, a ...any) {
			fmt.Printf("%s "+f+"\n", append([]any{time.Now().Format(time.TimeOnly)}, a...)...)
		},
	})
	p.DropAcks(*drop)
	if *cut > 0 {
		go func() {
			for range time.Tick(*cut) {
				p.Disconnect()
			}
		}()
	}
	fmt.Println(`Para simular un SMS recibido escribe: +525512345678 texto`)
	go func() {
		for in := bufio.NewScanner(os.Stdin); in.Scan(); {
			if from, text, ok := strings.Cut(strings.TrimSpace(in.Text()), " "); ok {
				p.Receive(from, text)
			}
		}
	}()
	if err := p.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
