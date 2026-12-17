package trends

import (
	"context"
	"testing"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/ai"
)

func TestDemoDigestPassesTheModelChecks(t *testing.T) {
	week := Series{HelpConversations: 12, ByHour: make([]int, 24), ByWeekday: make([]int, 7), ByCategory: map[string]int{"gezelschap": 8}}
	week.ByHour[19], week.ByHour[20], week.ByHour[21] = 4, 4, 2
	week.ByWeekday[5], week.ByWeekday[6] = 4, 3
	week.Invitations, week.ActivitiesStarted, week.ActivitiesCompleted = 5, 2, 1
	week.CaretakerHelp = 4
	prev := Series{HelpConversations: 6, ByHour: make([]int, 24), ByWeekday: make([]int, 7), ByCategory: map[string]int{}}
	prev.ByHour[19] = 3
	step := 2
	help := []StepHelp{{Activity: "koffie", Step: &step, Total: 4}}
	f := buildFigures(week, prev, nil, help)

	input, err := digestInput(testNow, f, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := DemoLLM{}.Chat(context.Background(), ai.ChatRequest{Messages: []ai.Message{
		{Role: "system", Content: digestPrompt}, {Role: "user", Content: string(input)}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Model != DemoModel {
		t.Errorf("model %q", resp.Model)
	}
	var c digestContent
	if err := applyModelOutput(resp.Content, f, &c); err != nil {
		t.Fatal(err)
	}
	if c.VerworpenSignalen != 0 {
		t.Errorf("%d uitspraken verworpen door de controle", c.VerworpenSignalen)
	}
	if len(c.Signalen) < 3 || c.Samenvatting == "" {
		t.Errorf("te weinig inhoud: %+v", c)
	}
	// Andere aanvragen (suggesties) horen onbeschikbaar te zijn, zodat de vaste regels gelden.
	if _, err := (DemoLLM{}).Chat(context.Background(), ai.ChatRequest{Messages: []ai.Message{{Role: "system", Content: suggestionPrompt}, {Role: "user", Content: "{}"}}}); err != ai.ErrUnavailable {
		t.Errorf("suggesties: %v", err)
	}
}

func TestDemoQuestionMatching(t *testing.T) {
	lib := []string{
		"Bij welke cliënten neemt het gebruik van de hulpknop het meest toe?",
		"Op welk moment van de dag wordt de hulpknop het meest gebruikt?",
		"Neemt het gebruik van de hulpknop in de avond toe?",
		"Wordt de slingbag in het weekend vaker vergeten of laten liggen?",
		"Heeft de aanpassing van de koffie-activiteit geholpen?",
		"Welke vragen komen het vaakst terug?",
	}
	cases := map[string]int{
		"Wanneer op de dag gebruiken cliënten de hulpknop het meest?": 1,
		"Wie gebruikt de hulpknop steeds meer, stijgt het gebruik?":   0,
		"Stijgt het gebruik in de avond?":                             2,
		"Wordt de tas in het weekend vergeten?":                       3,
		"Heeft de wijziging van het koffiesjabloon geholpen?":         4,
		"Welke vragen komen vaak terug?":                              5,
		"Wat is de hoofdstad van Frankrijk?":                          -1,
	}
	for q, want := range cases {
		best, bestScore := -1, 0.0
		for i, l := range lib {
			if s := demoScore(demoTokens(q), demoTokens(l)); s > bestScore {
				best, bestScore = i, s
			}
		}
		if bestScore < demoQuestionMinScore {
			best = -1
		}
		if best != want {
			t.Errorf("%q: kreeg %d (score %.2f), wil %d", q, best, bestScore, want)
		}
	}
}
