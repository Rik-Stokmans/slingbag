// Command demoseed vult de demo-organisatie "Demo Zorg" met verzonnen gegevens voor de trendomgeving
// (cliënten, slingbags, 8 weken historie, patronen, weekoverzichten en opgeslagen vragen).
//
//	demoseed                 vult alleen als de gegevens er nog niet staan (veilig om opnieuw te draaien)
//	demoseed --reset-demo    wist eerst alle gegevens van alleen de demo-organisatie en bouwt ze opnieuw op
//
// Verbinding: MIGRATE_DATABASE_URL (eigenaarsrol; nodig om te kunnen wissen) of anders DATABASE_URL.
// De API moet minstens één keer met DEMO_SEED=1 gedraaid hebben (die maakt de organisatie en de
// medewerkers). Andere organisaties worden nooit aangeraakt.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/demodata"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

func main() {
	reset := flag.Bool("reset-demo", false, "wis eerst alle gegevens van de demo-organisatie en bouw ze opnieuw op")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	url := os.Getenv("MIGRATE_DATABASE_URL")
	if url == "" {
		url = os.Getenv("DATABASE_URL")
	}
	if url == "" {
		fmt.Fprintln(os.Stderr, "FOUT: zet MIGRATE_DATABASE_URL (of DATABASE_URL).")
		os.Exit(1)
	}
	pool, err := db.Connect(ctx, url)
	if err != nil {
		fmt.Fprintln(os.Stderr, "FOUT:", err)
		os.Exit(1)
	}
	defer pool.Close()
	res, err := demodata.Run(ctx, pool, demodata.Options{Reset: *reset, Log: log})
	if err != nil {
		fmt.Fprintln(os.Stderr, "FOUT:", err)
		os.Exit(1)
	}
	if res.Skipped {
		fmt.Println("Trend-demogegevens staan er al; niets gedaan (gebruik --reset-demo om opnieuw te beginnen).")
		return
	}
	fmt.Printf("Trend-demogegevens klaar: %d cliënten, %d gebeurtenissen, %d gesprekssamenvattingen, %d hulpvragen, %d patronen met %d suggesties, %d weekoverzichten, %d vragen.\n",
		res.Clients, res.Events, res.Summaries, res.HelpRequests, res.Patterns, res.Suggestions, res.Digests, res.Questions)
}
