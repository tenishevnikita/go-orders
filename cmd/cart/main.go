package main

import (
	"log"

	"example.com/order-service/internal/cart"
	"example.com/order-service/internal/rpcserver"
)

func main() {
	if err := rpcserver.Run(cart.Register); err != nil {
		log.Fatal(err)
	}
}
