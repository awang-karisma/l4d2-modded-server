package main

import (
	"log"

	"l4d2panel/internal/panel"
)

func main() {
	if err := panel.Run(); err != nil {
		log.Fatal(err)
	}
}
