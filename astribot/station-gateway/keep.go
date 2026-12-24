package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/rlinf/rlark/astribot/station-gateway/hostprogram"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
)

// The flags of --keep-host-program, which the station-agent-host DaemonSet runs.
var (
	keepPath = flag.String("keep-host-program", "",
		"instead of running the tunnel: keep the machine's own station-gateway, "+
			"this file as the container sees it, at this program's version")
	keepName = flag.String("host-program-name", "/opt/rlark/bin/station-gateway",
		"the machine's station-gateway as its unit names it")
	dropIn = flag.String("unit-drop-in-directory", "",
		"with --keep-host-program: the drop-in directory of the machine's unit, as the container sees it")
	settled = flag.Bool("host-program-settled", false,
		"with --keep-host-program: exit 0 unless a new program is on trial, "+
			"this version was rejected, or the machine has this version and does not run it")
	apiDirectory = flag.String("station-api-directory", "",
		"with --keep-host-program: the directory of the machine's service configuration, "+
			"as the container sees it, in which to keep station-api.json and the CA")
)

func keepHostProgram() {
	k, err := hostprogram.New(*keepPath, *keepName, *observationPath, *dropIn,
		stationapi.Source{Directory: *apiDirectory, URL: *apiURL, CAFile: *apiCA})
	if err != nil {
		log.Fatalf("keep host program: %v", err)
	}
	if *settled {
		if err := k.Readiness(); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	k.Run(stop)
}
