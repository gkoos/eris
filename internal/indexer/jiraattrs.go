package indexer

import (
	"sort"
	"strings"

	"github.com/gkoos/eris/connectors/jira"
)

// Standard Jira attribute names. They are stored as the document's connector attributes, and
// the semantic ones are also repeated in the document text so a search finds an issue by its
// status, type, resolution, priority, components or labels.
const (
	attrIssueKey       = "issueKey"
	attrIssueType      = "issueType"
	attrStatus         = "status"
	attrStatusCategory = "statusCategory"
	attrPriority       = "priority"
	attrResolution     = "resolution"
	attrResolvedAt     = "resolvedAt"
	attrAssignee       = "assignee"
	attrReporter       = "reporter"
	attrLabels         = "labels"
	attrComponents     = "components"
)

// jiraHeader builds the fixed-order header lines: type, status, resolution, priority,
// components and labels. Each line is omitted when the issue does not report the value.
// Assignee, reporter, status category and resolution date stay metadata only.
func jiraHeader(fields jira.IssueFields) []string {
	lines := make([]string, 0, 6)
	add := func(label, value string) {
		if value = strings.TrimSpace(value); value != "" {
			lines = append(lines, label+": "+value)
		}
	}
	if fields.IssueType != nil {
		add("Type", fields.IssueType.Name)
	}
	if fields.Status != nil {
		add("Status", fields.Status.Name)
	}
	if fields.Resolution != nil {
		add("Resolution", fields.Resolution.Name)
	}
	if fields.Priority != nil {
		add("Priority", fields.Priority.Name)
	}
	if components := jiraComponents(fields.Components); len(components) > 0 {
		add("Components", strings.Join(components, ", "))
	}
	if labels := jiraLabels(fields.Labels); len(labels) > 0 {
		add("Labels", strings.Join(labels, ", "))
	}

	return lines
}

// jiraAttributes builds the fixed attribute set of an issue. A value the issue does not
// report stays absent; nothing is fabricated and no arbitrary field is stored.
func jiraAttributes(issue jira.Issue) map[string]any {
	fields := issue.Fields
	attributes := map[string]any{}

	setText := func(key, value string) {
		if value = strings.TrimSpace(value); value != "" {
			attributes[key] = value
		}
	}
	displayName := func(person *jira.Person) string {
		if person == nil {
			return ""
		}

		return person.DisplayName
	}

	setText(attrIssueKey, issue.Key)
	if fields.IssueType != nil {
		setText(attrIssueType, fields.IssueType.Name)
	}
	if fields.Status != nil {
		setText(attrStatus, fields.Status.Name)
		if fields.Status.StatusCategory != nil {
			setText(attrStatusCategory, fields.Status.StatusCategory.Key)
		}
	}
	if fields.Priority != nil {
		setText(attrPriority, fields.Priority.Name)
	}
	if fields.Resolution != nil {
		setText(attrResolution, fields.Resolution.Name)
	}
	if resolvedAt, ok := jira.Timestamp(fields.ResolutionDate); ok {
		attributes[attrResolvedAt] = resolvedAt
	}
	setText(attrAssignee, displayName(fields.Assignee))
	setText(attrReporter, displayName(fields.Reporter))
	if labels := jiraLabels(fields.Labels); len(labels) > 0 {
		attributes[attrLabels] = labels
	}
	if components := jiraComponents(fields.Components); len(components) > 0 {
		attributes[attrComponents] = components
	}

	return attributes
}

// jiraLabels returns the labels trimmed, without blanks and sorted, so a change of the
// server's ordering alone changes neither the attributes nor the rendered text.
func jiraLabels(labels []string) []string {
	out := make([]string, 0, len(labels))
	for _, label := range labels {
		if trimmed := strings.TrimSpace(label); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	sort.Strings(out)

	return out
}

// jiraComponents returns the component names, trimmed, without blanks and sorted.
func jiraComponents(components []jira.Named) []string {
	out := make([]string, 0, len(components))
	for _, component := range components {
		if trimmed := strings.TrimSpace(component.Name); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	sort.Strings(out)

	return out
}
