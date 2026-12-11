// Ejemplo en Go: envía un SMS o recibe webhooks verificando su firma.
//
//	SMSGATE_URL=... SMSGATE_KEY=... go run ./examples/go send 5512345678 "texto"
//	WEBHOOK_SECRET=whsec_... go run ./examples/go listen 127.0.0.1:9000
package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"
)

const maxSkew = 5 * time.Minute

// verify valida la firma sobre los bytes exactos del body.
func verify(secret, timestamp, signature string, body []byte, now time.Time) bool {
	sec, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || now.Sub(time.Unix(sec, 0)).Abs() > maxSkew {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signature))
}

func webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || !verify(os.Getenv("WEBHOOK_SECRET"), r.Header.Get("X-Smsgate-Timestamp"),
		r.Header.Get("X-Smsgate-Signature"), body, time.Now()) {
		http.Error(w, "firma inválida", http.StatusUnauthorized)
		return
	}
	fmt.Printf("%s\n", body) // puede repetirse: deduplica por el campo id
	w.WriteHeader(http.StatusNoContent)
}

func send(to, content string) error {
	body, err := json.Marshal(map[string]string{"to": to, "content": content})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, os.Getenv("SMSGATE_URL")+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("SMSGATE_KEY"))
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	fmt.Print(res.Status, " ")
	_, err = io.Copy(os.Stdout, res.Body)
	return err
}

func main() {
	switch {
	case len(os.Args) == 4 && os.Args[1] == "send":
		if err := send(os.Args[2], os.Args[3]); err != nil {
			log.Fatal(err)
		}
	case len(os.Args) == 3 && os.Args[1] == "listen" && os.Getenv("WEBHOOK_SECRET") != "":
		srv := &http.Server{Addr: os.Args[2], Handler: http.HandlerFunc(webhook), ReadHeaderTimeout: 5 * time.Second}
		log.Fatal(srv.ListenAndServe())
	default:
		log.Fatal("uso: send <número> <texto> | listen <dirección> (con WEBHOOK_SECRET)")
	}
}
