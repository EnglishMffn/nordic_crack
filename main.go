package main

import (
	"context"
	"flag"
	"log"
	"github.com/EnglishMffn/nordic_crack/internal/ftms"
	"github.com/EnglishMffn/nordic_crack/internal/ifit"
	"github.com/EnglishMffn/nordic_crack/internal/state"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"tinygo.org/x/bluetooth"
)

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)

	peripheralHCI := flag.String("peripheral-adapter", "hci0",
		"HCI adapter for the FTMS peripheral (phone-facing)")
	centralHCI := flag.String("central-adapter", "hci1",
		"HCI adapter for the iFit central (treadmill-facing; must be bonded to treadmill)")
	treadmillMAC := flag.String("treadmill-mac", "",
		"Bluetooth MAC address of the treadmill (required, e.g. AA:BB:CC:DD:EE:FF)")
	flag.Parse()

	if *treadmillMAC == "" {
		log.Fatal("--treadmill-mac is required (e.g. AA:BB:CC:DD:EE:FF)")
	}

	peripheral := bluetooth.NewAdapter(*peripheralHCI)
	if err := peripheral.Enable(); err != nil {
		log.Fatalf("peripheral adapter %s: %v", *peripheralHCI, err)
	}
	central := bluetooth.NewAdapter(*centralHCI)
	if err := central.Enable(); err != nil {
		log.Fatalf("central adapter %s: %v", *centralHCI, err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store := &state.Store{}

	advReady := make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		ftms.Run(ctx, store, peripheral, *peripheralHCI, advReady)
	}()
	go func() {
		defer wg.Done()
		<-advReady // wait for FTMS advert to be live before connecting to treadmill
		ifit.Run(ctx, store, central, *treadmillMAC)
	}()

	<-ctx.Done()
	log.Println("shutting down")

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		log.Println("clean shutdown")
	case <-time.After(5 * time.Second):
		log.Println("shutdown timed out; exiting anyway")
	}
}
