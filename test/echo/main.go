// Command echo is a TCP echo server, the tunnel target of the containerized end-to-end
// test. It listens on MOLE_ECHO_LISTEN (default ":7000").
package main

import (
	"io"
	"log"
	"net"
	"os"
)

func main() {
	addr := os.Getenv("MOLE_ECHO_LISTEN")
	if addr == "" {
		addr = ":7000"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("echo: listen %s: %v", addr, err)
	}
	log.Printf("echo: listening on %s", addr)
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Fatalf("echo: accept: %v", err)
		}
		go func(c net.Conn) {
			defer c.Close()
			_, _ = io.Copy(c, c)
		}(conn)
	}
}
