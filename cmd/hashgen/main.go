package main

import (
	"fmt"
	"os"

	"camera-server/internal/auth"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Println("uso: hashgen <senha>")
		os.Exit(1)
	}
	hash, err := auth.HashPassword(os.Args[1])
	if err != nil {
		fmt.Println("erro:", err)
		os.Exit(1)
	}
	fmt.Println(hash)
}
