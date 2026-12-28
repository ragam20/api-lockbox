package main

import (
	"log"

	"lockbox/internal/config"
	"lockbox/internal/security"
)

func main() {
	env, err := config.NewOpaqueSetupEnv()
	if err != nil {
		log.Fatal(err)
	}
	if err := security.InitOpaqueSetup(env); err != nil {
		log.Fatal(err)
	}
	log.Printf("Created OPAQUE setup at %s", env.App.OpaqueSetupPath)
}
