package service

import "encoding/json"

// responseFields renders the issue's Jira fields, leaving out what the issue does not report.
// The embedded comment collection is left out on purpose, so the comment endpoint answers.
func (i fakeJiraIssue) responseFields() map[string]any {
	fields := map[string]any{"summary": i.summary}
	if i.description != "" {
		fields["description"] = json.RawMessage(i.description)
	}
	if i.project != "" {
		fields["project"] = map[string]any{"key": i.project}
	}
	if i.issueType != "" {
		fields["issuetype"] = map[string]any{"name": i.issueType}
	}
	if i.status != "" {
		status := map[string]any{"name": i.status}
		if i.statusCategory != "" {
			status["statusCategory"] = map[string]any{"key": i.statusCategory}
		}
		fields["status"] = status
	}
	if i.priority != "" {
		fields["priority"] = map[string]any{"name": i.priority}
	}
	if i.resolution != "" {
		fields["resolution"] = map[string]any{"name": i.resolution}
	}
	if i.assignee != "" {
		fields["assignee"] = map[string]any{"displayName": i.assignee}
	}
	if i.reporter != "" {
		fields["reporter"] = map[string]any{"displayName": i.reporter}
	}
	if i.creator != "" {
		fields["creator"] = map[string]any{"displayName": i.creator}
	}
	if i.created != "" {
		fields["created"] = i.created
	}
	if i.updated != "" {
		fields["updated"] = i.updated
	}
	if len(i.labels) > 0 {
		fields["labels"] = i.labels
	}
	if len(i.components) > 0 {
		components := make([]map[string]any, 0, len(i.components))
		for _, name := range i.components {
			components = append(components, map[string]any{"name": name})
		}
		fields["components"] = components
	}

	return fields
}

// adfDoc wraps one paragraph of text in a valid ADF document.
func adfDoc(text string) string {
	quoted, _ := json.Marshal(text)

	return `{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":` + string(quoted) + `}]}]}`
}
