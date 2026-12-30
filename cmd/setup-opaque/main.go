package main

import (
	"log"
	"net"
	"os"

	"lockbox/internal/config"
	"lockbox/internal/security"
)

func main() {
	check := len(os.Args) == 2 && os.Args[1] == "--check"
	if len(os.Args) != 1 && !check {
		log.Fatal("usage: setup-opaque [--check]")
	}

	env, err := config.NewOpaqueSetupEnv()
	if err != nil {
		log.Fatal(err)
	}
	if check {
		if proxy := env.App.TrustedProxyIP; proxy != "" {
			ip := net.ParseIP(proxy)
			if !ip.IsGlobalUnicast() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
				log.Fatal("APP_TRUSTED_PROXY_IP must be a single proxy IP address")
			}
		}
		if _, err := security.LoadOpaqueSetup(env); err != nil {
			log.Fatal(err)
		}
		log.Print("OPAQUE setup validated")
		return
	}

	if err := security.InitOpaqueSetup(env); err != nil {
		log.Fatal(err)
	}
	log.Printf("Created OPAQUE setup at %s", env.App.OpaqueSetupPath)
}
