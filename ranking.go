package main

import (
	"slices"
	"strings"
	"time"
)

var eventInterests = []struct {
	label    string
	priority int
	terms    []string
}{
	{"Go", 6, []string{"golang", "gopher", "gophers", "gophercon", "go developer", "go language", "go meetup", "go programming", "go workshop", "in go", "with go"}},
	{"Infrastructure", 5, []string{"cloud native", "devops", "infra", "infrastructure", "k8s", "kubecon", "kubernetes", "linux", "observability", "platform engineering", "sre", "terraform"}},
	{"Open source", 4, []string{"open source", "opensource", "logiciel libre", "fosdem", "foss"}},
	{"AI tooling", 4, []string{"agentic", "ai agent", "ai agents", "ai tooling", "coding agent", "coding agents", "genai", "llm", "llms", "mcp", "rag"}},
}

func rankEvent(item entry, now time.Time) (int, string) {
	title := " " + titleKey(item.title+" "+strings.Join(item.topics, " ")) + " "
	detail := " " + titleKey(cleanText(item.detail)) + " "
	goTopic := slices.ContainsFunc(item.topics, func(topic string) bool { return strings.EqualFold(strings.TrimSpace(topic), "go") })
	priority, interest := 0, ""
	for _, category := range eventInterests {
		for _, term := range category.terms {
			term = " " + term + " "
			if (category.label == "Go" && goTopic) || strings.Contains(title, term) || strings.Contains(detail, term) {
				priority += category.priority
				if interest == "" {
					interest = category.label
				}
				break
			}
		}
	}
	if item.start.Before(now.AddDate(0, 0, 7)) {
		priority += 3
	} else if item.start.Before(now.AddDate(0, 0, 21)) {
		priority++
	}
	if weekday := item.start.In(now.Location()).Weekday(); weekday == time.Saturday || weekday == time.Sunday {
		priority++
	}
	return priority, interest
}
