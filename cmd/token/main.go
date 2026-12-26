package main

import (
	"fmt"
	"log"
	"os"

	"example.com/order-service/internal/auth"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("Использование: go run ./cmd/token <пользователь>")
	}
	tokens, err := auth.New(os.Getenv("JWT_SECRET"))
	if err != nil {
		log.Fatal(err)
	}
	token, err := tokens.Issue(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(token)
}
