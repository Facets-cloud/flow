package app

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"flow/internal/flowdb"
)

func unknownMessageRecipient(db *sql.DB, name string) error {
	reason := fmt.Sprintf("nobody by that name: %q", name)
	addresses, err := nearbyMessageAddresses(db, name)
	if err != nil {
		return fmt.Errorf("%s. Look up the exact address with flow list tasks or flow peer list (suggestions unavailable: %w)", reason, err)
	}
	if len(addresses) == 0 {
		return fmt.Errorf("%s. Look up the exact address with flow list tasks or flow peer list", reason)
	}
	var commands []string
	for _, address := range addresses {
		commands = append(commands, messageRetryCommand(address, false))
	}
	return fmt.Errorf("%s. Try one of:\n  %s", reason, strings.Join(commands, "\n  "))
}

func nearbyMessageAddresses(db *sql.DB, name string) ([]string, error) {
	tasks, err := flowdb.ListTasks(db, flowdb.TaskFilter{ExcludeDone: true})
	if err != nil {
		return nil, err
	}
	assignees, err := flowdb.ListTaskAssignees(db)
	if err != nil {
		return nil, err
	}
	peers, err := flowdb.ListPeers(db)
	if err != nil {
		return nil, err
	}

	addresses := make(map[string]string)
	for _, task := range tasks {
		assignee := taskMessageAssignee(task)
		if strings.Contains(assignee, "/") {
			assignee = busUser
		}
		addresses[task.Slug] = assignee + "/" + task.Slug
	}
	for _, assignee := range assignees {
		if !strings.Contains(assignee, "/") {
			addresses[assignee] = assignee
		}
	}
	for _, peer := range peers {
		if peer.Blocked {
			delete(addresses, peer.Name)
		} else {
			addresses[peer.Name] = peer.Name
		}
	}

	type match struct {
		name, address string
		distance      int
	}
	input := []rune(strings.ToLower(name))
	limit := max(1, min(3, len(input)/3))
	var matches []match
	for candidate, address := range addresses {
		folded := strings.ToLower(candidate)
		if n := utf8.RuneCountInString(folded); n < len(input)-limit || n > len(input)+limit {
			continue
		}
		if distance := messageEditDistance(input, []rune(folded)); distance <= limit {
			matches = append(matches, match{candidate, address, distance})
		}
	}
	slices.SortFunc(matches, func(a, b match) int {
		if a.distance != b.distance {
			return a.distance - b.distance
		}
		return strings.Compare(a.name, b.name)
	})
	var out []string
	for _, m := range matches[:min(3, len(matches))] {
		address := m.address
		if assignee, slug, task := strings.Cut(address, "/"); task {
			address = taskMessageAddress(db, assignee, slug)
		}
		out = append(out, address)
	}
	return out, nil
}

// Count adjacent transpositions as a single typo.
func messageEditDistance(a, b []rune) int {
	older := make([]int, len(b)+1)
	prev := make([]int, len(b)+1)
	row := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i, from := range a {
		row[0] = i + 1
		for j, to := range b {
			cost := 0
			if from != to {
				cost = 1
			}
			row[j+1] = min(row[j]+1, prev[j+1]+1, prev[j]+cost)
			if i > 0 && j > 0 && from == b[j-1] && a[i-1] == to {
				row[j+1] = min(row[j+1], older[j-1]+1)
			}
		}
		older, prev, row = prev, row, older
	}
	return prev[len(b)]
}
