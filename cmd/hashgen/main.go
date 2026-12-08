package main

import (
	"flag"
	"fmt"
	"os"

	"camera-server/internal/auth"
)

func main() {
	genToken := flag.Bool("token", false, "gera um token aleatório e o ingest_token_hash para câmera externa (push_ingest)")
	flag.Parse()

	if *genToken {
		token, hash, err := auth.GenerateIngestToken()
		if err != nil {
			fmt.Println("erro:", err)
			os.Exit(1)
		}
		fmt.Printf("token: %s\n", token)
		fmt.Printf("ingest_token_hash: %s\n", hash)
		return
	}

	if flag.NArg() != 1 {
		fmt.Println("uso: hashgen <senha> | hashgen -token")
		os.Exit(1)
	}
	hash, err := auth.HashPassword(flag.Arg(0))
	if err != nil {
		fmt.Println("erro:", err)
		os.Exit(1)
	}
	fmt.Println(hash)
}
