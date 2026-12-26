package main

import (
	"log"

	"example.com/order-service/internal/catalog"
	"example.com/order-service/internal/rpcserver"
)

func main() {
	if err := rpcserver.Run(catalog.Register); err != nil {
		log.Fatal(err)
	}
}
