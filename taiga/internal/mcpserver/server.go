package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"ntdsk.com/taiga/internal/policy"
	"ntdsk.com/taiga/internal/taiga"
)

const (
	DEFAULT_LIST_LIMIT      = 50
	DISPLAY_CAP             = 50
	DEFAULT_ACTIVITY_LIMIT  = 20
	MAX_ACTIVITY_LIMIT      = 100
	DEFAULT_SEARCH_LIMIT    = 10
	MAX_SEARCH_LIMIT        = 30
	SEARCH_FETCH_LIMIT      = 100
	SNIPPET_CHARS           = 90
	DEFAULT_PROJECT_ACTIVES = 5
	MAX_PROJECT_ACTIVES     = 20
	DEFAULT_MAX_UPLOAD_MB   = 10
	MAX_PAGE_SIZE           = 1000
	CARD                    = "card"
	ISSUE                   = "issue"
	TASK                    = "task"
	USERSTORY               = "userstory"
)

type Server struct {
	client   *taiga.Client
	guard    *policy.Guard
	allowAct bool
}

var redactEnabled = true

func redactDisabled(v string) bool {
	if v == "false" {
		return true
	}
	if v == "0" {
		return true
	}
	if v == "no" {
		return true
	}
	return v == "off"
}

func New(client *taiga.Client) *Server {
	if redactDisabled(strings.ToLower(strings.TrimSpace(os.Getenv("TAIGA_REDACT")))) {
		redactEnabled = false
	}

	guard := policy.New(policy.Options{
		BannedWords:    envList("TAIGA_BANNED_WORDS"),
		MaxUploadBytes: int64(envInt("TAIGA_MAX_UPLOAD_MB", DEFAULT_MAX_UPLOAD_MB)) * MEGABYTE,
	})

	return &Server{client: client, guard: guard, allowAct: envEnabled("TAIGA_ALLOW_ACT")}
}

func envList(name string) []string {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return nil
	}

	out := []string{}
	for _, part := range strings.Split(value, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func envInt(name string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil {
		return fallback
	}
	if n <= 0 {
		return fallback
	}
	return n
}

func envEnabled(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "true", "1", "yes", "on":
		return true
	default:
		return false
	}
}

func (s *Server) Register(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "taiga_list",
		Description: "List projects, cards (user stories), issues, tasks, project members or recent activity. Set 'entity' (project|card|issue|task|user|activity). For project: filters member/page/page_size. For card/issue/task: require 'project_id' and use only the filters valid for that entity. For user: requires 'project_id' and returns each member's user id (use filter_value to match a name/username). For activity: project_id optional (0 = all), use my=true for your own, card_id/issue_id/task_id to see one item's history, and since/until (RFC3339 or YYYY-MM-DD) to bound by modification date. Set 'count_only' to get just the total count.",
	}, s.listItems)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "taiga_get",
		Description: "Get a project (by project_id or slug), a card/issue/task (by id or ref+project_id), or your own user (entity=info: id, username, name, email, roles and the projects you are a member of). Set 'entity' (project|card|issue|task|info).",
	}, s.get)
	if s.allowAct {
		mcp.AddTool(server, &mcp.Tool{
			Name:        "taiga_change",
			Description: "Change a card's, issue's or task's status, assignees and/or tags, and/or post a comment. Set 'entity', 'item_id' or 'ref'+'project_id', plus 'status_id' (see taiga_get), 'assigned_to'/'assigned_users', 'add_tags'/'remove_tags' and/or 'comment'. Use action=edit_comment/delete_comment/undelete_comment with comment_id (from taiga_get) to manage an existing comment. The comment text is screened before posting: profanity, credentials, PII and internal IPs/hostnames are rejected.",
		}, s.change)
	}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "taiga_search",
		Description: "Search cards, issues, tasks (subject/ref), projects (name/slug/description), wiki pages and comments. 'scope' is a comma-separated list (default cards,issues,tasks,projects). scope=wiki requires project_id; scope=comments requires card_id, issue_id or task_id. project_id scopes the cards/issues/tasks search; limit caps results (default 10, max 30).",
	}, s.search)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "taiga_attachment",
		Description: attachmentDescription(s.allowAct),
	}, s.attachment)
}

func attachmentDescription(allowUpload bool) string {
	if allowUpload {
		return "List, download, upload or delete attachments of a card, issue or task. Set 'entity' and 'action' (list|download|upload|delete). 'list' requires object_id & project_id; 'download' and 'delete' require attachment_id; 'upload' requires object_id, project_id and source_path (any readable file; secret-like names/extensions, archives and disk images are rejected)."
	}
	return "List or download attachments of a card, issue or task. Set 'entity' and 'action' (list|download). 'list' requires object_id & project_id; 'download' requires attachment_id."
}

type ListActivityInput struct {
	ProjectID *int   `json:"project_id,omitempty" jsonschema:"Filter by project"`
	My        *bool  `json:"my,omitempty" jsonschema:"Only your activities"`
	Limit     *int   `json:"limit,omitempty" jsonschema:"Max items (max 100, default 20)"`
	CardID    *int   `json:"card_id,omitempty" jsonschema:"Card ID; show only its activities"`
	IssueID   *int   `json:"issue_id,omitempty" jsonschema:"Issue ID; show only its activities"`
	TaskID    *int   `json:"task_id,omitempty" jsonschema:"Task ID; show only its activities"`
	Since     string `json:"since,omitempty" jsonschema:"Only entries modified at/after this moment (RFC3339 or YYYY-MM-DD)"`
	Until     string `json:"until,omitempty" jsonschema:"Only entries modified at/before this moment (RFC3339 or YYYY-MM-DD)"`
}

func parseBound(value string, endOfDay bool) (time.Time, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return time.Time{}, nil
	}

	parsed, err := time.Parse(time.RFC3339, text)
	if err == nil {
		return parsed, nil
	}

	day, err := time.Parse("2006-01-02", text)
	if err != nil {
		return time.Time{}, fmt.Errorf("data inválida %q (use RFC3339 ou AAAA-MM-DD)", value)
	}

	if endOfDay {
		return day.Add(24 * time.Hour), nil
	}

	return day, nil
}

func filterActivity(items []activityItem, since, until time.Time) []activityItem {
	out := make([]activityItem, 0, len(items))
	for _, item := range items {
		moment := parseActivityTime(item.modified)
		if moment.IsZero() {
			out = append(out, item)
			continue
		}

		if !since.IsZero() {
			if moment.Before(since) {
				continue
			}
		}

		if !until.IsZero() {
			if moment.After(until) {
				continue
			}
		}

		out = append(out, item)
	}
	return out
}

type activityItem struct {
	kind     string
	id       int
	ref      int
	subject  string
	status   string
	assigned string
	modified string
	action   string
}

func hasItemFilter(input ListActivityInput) bool {
	if input.CardID != nil {
		return true
	}
	if input.IssueID != nil {
		return true
	}
	return input.TaskID != nil
}

func activityLimit(input ListActivityInput) int {
	if input.Limit == nil {
		return DEFAULT_ACTIVITY_LIMIT
	}

	if *input.Limit <= 0 {
		return DEFAULT_ACTIVITY_LIMIT
	}

	if *input.Limit > MAX_ACTIVITY_LIMIT {
		return MAX_ACTIVITY_LIMIT
	}

	return *input.Limit
}

func activityProjectID(input ListActivityInput) int {
	if input.ProjectID == nil {
		return 0
	}
	return *input.ProjectID
}

func (s *Server) listActivity(ctx context.Context, input ListActivityInput) (*mcp.CallToolResult, any, error) {
	if hasItemFilter(input) {
		return s.listItemActivity(ctx, input)
	}

	limit := activityLimit(input)
	projectID := activityProjectID(input)

	since, err := parseBound(input.Since, false)
	if err != nil {
		return nil, nil, err
	}

	until, err := parseBound(input.Until, true)
	if err != nil {
		return nil, nil, err
	}

	fetch := limit
	if !since.IsZero() {
		fetch = MAX_ACTIVITY_LIMIT
	}
	if !until.IsZero() {
		fetch = MAX_ACTIVITY_LIMIT
	}

	myID := 0
	if input.My != nil {
		if *input.My {
			myID = s.loadCurrentUser(ctx)
		}
	}

	query := url.Values{
		"page":      []string{"1"},
		"page_size": []string{strconv.Itoa(fetch)},
	}

	if projectID > 0 {
		query.Set("project", strconv.Itoa(projectID))
	}
	if myID > 0 {
		query.Set("user", strconv.Itoa(myID))
	}

	raw, _, err := s.client.ListJSON(ctx, "/timeline", query, true)
	if err == nil {
		items := activityItemsFromTimeline(raw)
		if len(items) > 0 {
			items = filterActivity(items, since, until)
			sort.Slice(items, func(i, j int) bool { return items[i].modified > items[j].modified })
			if len(items) > limit {
				items = items[:limit]
			}
			return textResult(formatActivityTable(items))
		}
	}

	items := []activityItem{}
	items = append(items, s.fetchRecentItems(ctx, "/userstories", CARD, projectID, myID, fetch)...)
	items = append(items, s.fetchRecentItems(ctx, "/issues", ISSUE, projectID, myID, fetch)...)
	items = filterActivity(items, since, until)
	sort.Slice(items, func(i, j int) bool { return items[i].modified > items[j].modified })
	if len(items) > limit {
		items = items[:limit]
	}

	s.enrichActivityActions(ctx, items)
	return textResult(formatActivityTable(items))
}

func historyKind(kind string) string {
	if kind == CARD {
		return USERSTORY
	}
	return kind
}

func activityTarget(input ListActivityInput) (string, int) {
	switch {
	case input.CardID != nil:
		return CARD, *input.CardID
	case input.IssueID != nil:
		return ISSUE, *input.IssueID
	default:
		return TASK, *input.TaskID
	}
}

func activityEndpoint(kind string, id int) string {
	return fmt.Sprintf("/%s/%d", historyKind(kind), id)
}

func itemSummary(itemData any) (string, int, string) {
	m, ok := itemData.(map[string]any)
	if !ok {
		return "", 0, ""
	}

	return displayValue(m["subject"]), displayInt(m["ref"]), translateStatus(resolveName(m, "status"))
}

func historyAction(m map[string]any) string {
	if commentDeleted(m) {
		return "🗑️ apagou um comentário"
	}

	comment := strings.TrimSpace(displayValue(m["comment"]))
	if comment != "" {
		return fmt.Sprintf("💬 %s", comment)
	}

	diff, ok := m["diff"].(map[string]any)
	if ok {
		return summarizeHistoryDiff(diff)
	}

	return "📝 Modificado"
}

func commentDeleted(m map[string]any) bool {
	return strings.TrimSpace(displayValue(m["delete_comment_date"])) != ""
}

func historyHidden(m map[string]any) bool {
	return displayBool(m["is_hidden"])
}

func historyViews(entries []any) []historyEntryView {
	views := make([]historyEntryView, 0, len(entries))
	for _, it := range entries {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}

		if historyHidden(m) {
			continue
		}

		author := redactName(resolveCommentAuthor(m))
		if author == "" {
			author = DASH
		}

		views = append(views, historyEntryView{
			id:     displayValue(m["id"]),
			author: author,
			date:   displayValue(m["created_at"]),
			action: historyAction(m),
		})
	}

	reverse(views)
	return views
}

func reverse(views []historyEntryView) {
	for i := 0; i < len(views)/2; i++ {
		views[i], views[len(views)-1-i] = views[len(views)-1-i], views[i]
	}
}

func (s *Server) listItemActivity(ctx context.Context, input ListActivityInput) (*mcp.CallToolResult, any, error) {
	kind, id := activityTarget(input)
	if id <= 0 {
		return nil, nil, fmt.Errorf("o id do %s deve ser maior que zero", kind)
	}

	historyKindValue := historyKind(kind)

	itemData, _, err := s.client.GetJSON(ctx, activityEndpoint(kind, id), url.Values{})
	if err != nil {
		return nil, nil, err
	}

	subject, ref, status := itemSummary(itemData)

	endpoint := fmt.Sprintf("/history/%s/%d", historyKindValue, id)
	raw, _, err := s.client.GetJSON(ctx, endpoint, url.Values{})
	if err != nil {
		return nil, nil, err
	}

	entries, ok := raw.([]any)
	if !ok {
		return textResult("Nenhuma atividade encontrada para este item.")
	}

	if len(entries) == 0 {
		return textResult("Nenhuma atividade encontrada para este item.")
	}

	views := historyViews(entries)
	if input.Limit != nil {
		if *input.Limit > 0 {
			if len(views) > *input.Limit {
				views = views[:*input.Limit]
			}
		}
	}

	return textResult(formatHistoryTable(kind, ref, subject, status, views))
}

func (s *Server) fetchRecentItems(ctx context.Context, endpoint, kind string, projectID, assignedTo, limit int) []activityItem {
	return s.fetchRecentItemsWithFilters(ctx, endpoint, kind, projectID, limit, nil, nil, intPtrOrNil(assignedTo), "")
}

func intPtrOrNil(value int) *int {
	if value <= 0 {
		return nil
	}
	return &value
}

func setPositiveQuery(query url.Values, key string, value *int) {
	if value == nil {
		return
	}
	if *value <= 0 {
		return
	}
	query.Set(key, strconv.Itoa(*value))
}

func (s *Server) fetchRecentItemsWithFilters(ctx context.Context, endpoint, kind string, projectID, limit int, swimlaneID, statusID, assignedTo *int, tags string) []activityItem {
	query := url.Values{
		"order_by":  []string{"-modified_date"},
		"page":      []string{"1"},
		"page_size": []string{strconv.Itoa(limit)},
	}

	if projectID > 0 {
		query.Set("project", strconv.Itoa(projectID))
	}

	setPositiveQuery(query, "assigned_to", assignedTo)
	setPositiveQuery(query, "status", statusID)
	setPositiveQuery(query, "swimlane", swimlaneID)

	if strings.TrimSpace(tags) != "" {
		query.Set("tags", strings.TrimSpace(tags))
	}

	raw, _, err := s.client.ListJSON(ctx, endpoint, query, true)
	if err != nil {
		return nil
	}

	items, ok := raw.([]any)
	if !ok {
		return nil
	}

	out := make([]activityItem, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}

		out = append(out, activityItem{
			kind:     kind,
			id:       displayInt(m["id"]),
			ref:      displayInt(m["ref"]),
			subject:  displayValue(m["subject"]),
			status:   resolveName(m, "status"),
			assigned: redactName(resolveName(m, "assigned_to")),
			modified: displayValue(m["modified_date"]),
		})
	}

	return out
}

func (s *Server) enrichActivityActions(ctx context.Context, items []activityItem) {
	wg := sync.WaitGroup{}
	for i := range items {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			items[index].action = s.loadLastAction(ctx, items[index].kind, items[index].id)
		}(i)
	}
	wg.Wait()
}

func timelineItems(raw any) []any {
	items, ok := raw.([]any)
	if ok {
		return items
	}

	envelope, ok := raw.(map[string]any)
	if !ok {
		return nil
	}

	for _, key := range []string{"events", "activities", "timeline", "results", "data"} {
		candidate, ok := envelope[key].([]any)
		if ok {
			return candidate
		}
	}

	return nil
}

func timelineKind(kind string) string {
	if strings.Contains(kind, "issue") {
		return ISSUE
	}
	return CARD
}

func timelineActor(m map[string]any, actorValue any) string {
	actor := redactName(displayValue(actorValue))
	if actor != "" {
		return actor
	}

	actorMap, ok := actorValue.(map[string]any)
	if !ok {
		return ""
	}

	actor = redactName(displayValue(firstValue(actorMap, "full_name_display", "full_name", "username", "name")))
	if actor == "objeto" {
		return ""
	}

	return actor
}

func timelineActivity(m map[string]any) activityItem {
	obj := firstMap(m, "content", "object", "item")
	if obj == nil {
		obj = m
	}

	subject := displayValue(firstValue(obj, "subject", "name", "title"))
	if subject == "" {
		subject = displayValue(firstValue(m, "subject", "name", "title"))
	}

	modified := displayValue(firstValue(m, "created_at", "created_date", "created", "timestamp", "date", "modified_date"))
	if modified == "" {
		modified = displayValue(firstValue(obj, "modified_date", "created_date"))
	}

	action := redactText(displayValue(firstValue(m, "description", "event", "event_type", "verb", "action")))
	if action == "" {
		action = "📝 Modificado"
	}

	return activityItem{
		kind:     timelineKind(strings.ToLower(firstStringValue(m, "type", "event_type", "content_type"))),
		id:       displayInt(firstValue(obj, "id")),
		ref:      displayInt(firstValue(obj, "ref", "reference")),
		subject:  subject,
		status:   translateStatus(displayValue(firstValue(obj, "status"))),
		assigned: timelineActor(m, firstValue(m, "user", "author", "actor", "by")),
		modified: modified,
		action:   action,
	}
}

func activityItemsFromTimeline(raw any) []activityItem {
	items := timelineItems(raw)
	out := make([]activityItem, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, timelineActivity(m))
	}
	return out
}

func firstValue(m map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := m[key]; ok {
			if value != nil {
				return value
			}
		}
	}
	return nil
}

func firstStringValue(m map[string]any, keys ...string) string {
	return displayValue(firstValue(m, keys...))
}

func firstMap(m map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		if value, ok := m[key].(map[string]any); ok {
			return value
		}
	}
	return nil
}

func (s *Server) recentProjectActivity(ctx context.Context, projectID, limit int, swimlaneID, statusID, assignedTo *int, tags string) []activityItem {
	if projectID <= 0 {
		return nil
	}

	items := append(
		s.fetchRecentItemsWithFilters(ctx, "/userstories", CARD, projectID, limit, swimlaneID, statusID, assignedTo, tags),
		s.fetchRecentItemsWithFilters(ctx, "/issues", ISSUE, projectID, limit, nil, statusID, assignedTo, tags)...,
	)

	sort.SliceStable(items, func(i, j int) bool {
		return parseActivityTime(items[i].modified).After(parseActivityTime(items[j].modified))
	})

	if len(items) > limit {
		items = items[:limit]
	}

	s.enrichActivityActions(ctx, items)
	return items
}

func parseActivityTime(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

func (s *Server) getInfo(ctx context.Context) (*mcp.CallToolResult, any, error) {
	raw, _, err := s.client.GetJSON(ctx, "/users/me", url.Values{})
	if err != nil {
		return nil, nil, err
	}

	user, ok := raw.(map[string]any)
	if !ok {
		return nil, nil, errors.New("usuário atual inválido")
	}

	userID := displayInt(user["id"])
	if userID <= 0 {
		return nil, nil, errors.New("usuário atual sem id")
	}

	query := url.Values{
		"member":    []string{strconv.Itoa(userID)},
		"page":      []string{"1"},
		"page_size": []string{strconv.Itoa(DEFAULT_LIST_LIMIT)},
	}

	projects, meta, err := s.client.ListJSON(ctx, "/projects", query, true)
	if err != nil {
		return nil, nil, err
	}

	return textResult(formatUserInfo(user, projects, meta))
}

func (s *Server) loadCurrentUser(ctx context.Context) int {
	raw, _, err := s.client.GetJSON(ctx, "/users/me", url.Values{})
	if err != nil {
		return 0
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return 0
	}
	return displayInt(m["id"])
}

type GetInput struct {
	Entity        string `json:"entity" jsonschema:"Object type: project, card, issue, task or info"`
	ID            *int   `json:"id,omitempty" jsonschema:"Item ID (cards/issues/tasks)"`
	Ref           *int   `json:"ref,omitempty" jsonschema:"Item ref number (cards/issues/tasks)"`
	ProjectID     *int   `json:"project_id,omitempty" jsonschema:"Project ID (to fetch a project by ID, or required when using ref)"`
	Slug          string `json:"slug,omitempty" jsonschema:"Project slug (projects only; alternative to project_id)"`
	SwimlaneID    *int   `json:"swimlane_id,omitempty" jsonschema:"Filter recent activity by swimlane (projects only)"`
	StatusID      *int   `json:"status_id,omitempty" jsonschema:"Filter recent activity by status (projects only)"`
	AssignedTo    *int   `json:"assigned_to,omitempty" jsonschema:"Filter recent activity by assignee (projects only)"`
	Tags          string `json:"tags,omitempty" jsonschema:"Filter recent activity by tags (projects only)"`
	ActivityLimit *int   `json:"activity_limit,omitempty" jsonschema:"Number of recent activities (1-20, default 5) (projects only)"`
}

type ListItemsInput struct {
	Entity       string `json:"entity" jsonschema:"Object type: project, card, issue, task, user or activity"`
	Member       *int   `json:"member,omitempty" jsonschema:"Member ID; omit to list all visible projects (projects only)"`
	ProjectID    int    `json:"project_id" jsonschema:"Project ID (required for card/issue/task/user; ignored for project; optional for activity = all)"`
	My           *bool  `json:"my,omitempty" jsonschema:"Only your own activity (activity only)"`
	Limit        *int   `json:"limit,omitempty" jsonschema:"Max items, default 20, max 100 (activity only)"`
	CardID       *int   `json:"card_id,omitempty" jsonschema:"Card ID; show only its activity (activity only)"`
	IssueID      *int   `json:"issue_id,omitempty" jsonschema:"Issue ID; show only its activity (activity only)"`
	TaskID       *int   `json:"task_id,omitempty" jsonschema:"Task ID; show only its activity (activity only)"`
	StatusID     *int   `json:"status_id,omitempty" jsonschema:"Filter by status ID"`
	SwimlaneID   *int   `json:"swimlane_id,omitempty" jsonschema:"Filter by swimlane ID (cards only)"`
	MilestoneID  *int   `json:"milestone_id,omitempty" jsonschema:"Filter by milestone ID (cards/tasks)"`
	UserStoryID  *int   `json:"user_story_id,omitempty" jsonschema:"Filter by parent card ID (tasks only)"`
	AssignedTo   *int   `json:"assigned_to,omitempty" jsonschema:"Filter by assignee ID"`
	SeverityID   *int   `json:"severity_id,omitempty" jsonschema:"Filter by severity ID (issues only)"`
	PriorityID   *int   `json:"priority_id,omitempty" jsonschema:"Filter by priority ID (issues only)"`
	TypeID       *int   `json:"type_id,omitempty" jsonschema:"Filter by type ID (issues only)"`
	Tags         string `json:"tags,omitempty" jsonschema:"Comma-separated tags"`
	Closed       *bool  `json:"closed,omitempty" jsonschema:"Filter by closed status"`
	Blocked      *bool  `json:"blocked,omitempty" jsonschema:"Only blocked (true) or unblocked (false) cards (cards only)"`
	FilterColumn string `json:"filter_column,omitempty" jsonschema:"Column to filter rows by (subject, status, assignee, closed, blocked, ref, id, modified)"`
	FilterValue  string `json:"filter_value,omitempty" jsonschema:"Value (substring, case-insensitive) combined with filter_column"`
	Page         *int   `json:"page,omitempty" jsonschema:"Page number (1-based; default 50 per page)"`
	PageSize     *int   `json:"page_size,omitempty" jsonschema:"Items per page (1-1000)"`
	CountOnly    *bool  `json:"count_only,omitempty" jsonschema:"Return only the total count of matching items"`
}

type ChangeInput struct {
	Entity        string   `json:"entity" jsonschema:"Object type: card, issue or task"`
	Action        string   `json:"action,omitempty" jsonschema:"Action: 'change' (default), 'edit_comment', 'delete_comment' or 'undelete_comment'"`
	CommentID     *string  `json:"comment_id,omitempty" jsonschema:"History entry id (UUID) of the comment (required for comment actions; see taiga_get or taiga_search scope=comments)"`
	ItemID        *int     `json:"item_id,omitempty" jsonschema:"Item ID"`
	Ref           *int     `json:"ref,omitempty" jsonschema:"Item ref number"`
	ProjectID     *int     `json:"project_id,omitempty" jsonschema:"Project ID (required when using ref)"`
	StatusID      *int     `json:"status_id,omitempty" jsonschema:"Target status ID (see taiga_get)"`
	AssignedTo    *int     `json:"assigned_to,omitempty" jsonschema:"Primary assignee user ID (single, legacy field)"`
	AssignedUsers []int    `json:"assigned_users,omitempty" jsonschema:"Full list of assignee user IDs; replaces the current assignees (empty list clears; assigned_to is cleared when omitted)"`
	AddTags       []string `json:"add_tags,omitempty" jsonschema:"Tags to add (use the project tags spelling)"`
	RemoveTags    []string `json:"remove_tags,omitempty" jsonschema:"Tags to remove"`
	Comment       string   `json:"comment,omitempty" jsonschema:"Comment to post on the item (screened for profanity, credentials, PII and internal hosts before posting)"`
}

type AttachmentInput struct {
	Entity       string `json:"entity" jsonschema:"Object type: card, issue or task"`
	Action       string `json:"action" jsonschema:"Action: 'list', 'download', 'upload' or 'delete'"`
	ObjectID     int    `json:"object_id,omitempty" jsonschema:"Item ID (required for action=list and action=upload)"`
	ProjectID    int    `json:"project_id,omitempty" jsonschema:"Project ID (required for action=list and action=upload)"`
	AttachmentID int    `json:"attachment_id,omitempty" jsonschema:"Attachment ID (required for action=download)"`
	Filename     string `json:"filename,omitempty" jsonschema:"Output filename (defaults to Taiga's name)"`
	Path         string `json:"path,omitempty" jsonschema:"Output path (defaults to the configured directory)"`
	SourcePath   string `json:"source_path,omitempty" jsonschema:"Local file to upload (required for action=upload); any readable file, but secret-like names/extensions and archives/images are rejected"`
	Description  string `json:"description,omitempty" jsonschema:"Attachment description (action=upload; screened like a comment)"`
	FromComment  bool   `json:"from_comment,omitempty" jsonschema:"Mark the upload as a comment attachment (hidden from the attachments list, meant to be embedded in the comment markdown)"`
}

func itemCountLabel(isCard, isIssue bool) string {
	if isCard {
		return "cards"
	}
	if isIssue {
		return "issues"
	}
	return "tasks"
}

func listEntityConfig(entity string) (endpoint string, columns map[string]string, isCard, isIssue, isProject bool, err error) {
	switch entity {
	case "project", "projects":
		return "/projects", nil, false, false, true, nil
	case "userstory", "userstories", "card", "cards":
		return "/userstories", cardColumns(), true, false, false, nil
	case "issue", "issues":
		return "/issues", issueColumns(), false, true, false, nil
	case "task", "tasks", "subtask":
		return "/tasks", taskColumns(), false, false, false, nil
	default:
		return "", nil, false, false, false, fmt.Errorf("entidade inválida: %q (use 'project', 'card', 'issue' ou 'task')", entity)
	}
}

func (s *Server) listProjects(ctx context.Context, endpoint string, input ListItemsInput) (*mcp.CallToolResult, any, error) {
	query, paginated, err := paging(input.Page, input.PageSize)
	if err != nil {
		return nil, nil, err
	}

	if input.Member != nil {
		if err := positive("member", *input.Member); err != nil {
			return nil, nil, err
		}
		query.Set("member", strconv.Itoa(*input.Member))
	}

	if input.CountOnly != nil {
		if *input.CountOnly {
			count, err := s.countItems(ctx, endpoint, query)
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("📊 **Total de projetos: %s**\n", formatInt(count)))
		}
	}

	data, meta, err := s.client.ListJSON(ctx, endpoint, query, paginated)
	if err != nil {
		return nil, nil, err
	}
	return textResult(formatProjectsTable(data, meta))
}

func cardFilters(query url.Values, input ListItemsInput) ([]string, error) {
	filters := []string{}

	if input.SwimlaneID != nil {
		if err := positive("swimlane_id", *input.SwimlaneID); err != nil {
			return nil, err
		}
		query.Set("swimlane", strconv.Itoa(*input.SwimlaneID))
		filters = append(filters, fmt.Sprintf("baia = %d", *input.SwimlaneID))
	}

	if input.MilestoneID != nil {
		if err := positive("milestone_id", *input.MilestoneID); err != nil {
			return nil, err
		}
		query.Set("milestone", strconv.Itoa(*input.MilestoneID))
		filters = append(filters, fmt.Sprintf("marco = %d", *input.MilestoneID))
	}

	if input.Blocked != nil {
		query.Set("is_blocked", strconv.FormatBool(*input.Blocked))
		filters = append(filters, fmt.Sprintf("bloqueado = %v", *input.Blocked))
	}

	if input.StatusID != nil {
		filters = append(filters, fmt.Sprintf("status = %d", *input.StatusID))
	}

	if input.AssignedTo != nil {
		filters = append(filters, fmt.Sprintf("responsável = %d", *input.AssignedTo))
	}

	if strings.TrimSpace(input.Tags) != "" {
		filters = append(filters, fmt.Sprintf("tags = %s", strings.TrimSpace(input.Tags)))
	}

	if input.Closed != nil {
		filters = append(filters, fmt.Sprintf("fechado = %v", *input.Closed))
	}

	return filters, nil
}

func issueFilters(query url.Values, input ListItemsInput) error {
	values := []struct {
		name  string
		value *int
	}{
		{"severity", input.SeverityID},
		{"priority", input.PriorityID},
		{"type", input.TypeID},
	}

	for _, v := range values {
		if v.value == nil {
			continue
		}
		if err := positive(v.name, *v.value); err != nil {
			return err
		}
		query.Set(v.name, strconv.Itoa(*v.value))
	}

	return nil
}

func taskFilters(query url.Values, input ListItemsInput) error {
	if input.MilestoneID != nil {
		if err := positive("milestone_id", *input.MilestoneID); err != nil {
			return err
		}
		query.Set("milestone", strconv.Itoa(*input.MilestoneID))
	}

	if input.UserStoryID != nil {
		if err := positive("user_story_id", *input.UserStoryID); err != nil {
			return err
		}
		query.Set("user_story", strconv.Itoa(*input.UserStoryID))
	}

	return nil
}

func commonFilters(query url.Values, input ListItemsInput) error {
	if input.StatusID != nil {
		if err := positive("status_id", *input.StatusID); err != nil {
			return err
		}
		query.Set("status", strconv.Itoa(*input.StatusID))
	}

	if input.AssignedTo != nil {
		if err := positive("assigned_to", *input.AssignedTo); err != nil {
			return err
		}
		query.Set("assigned_to", strconv.Itoa(*input.AssignedTo))
	}

	if strings.TrimSpace(input.Tags) != "" {
		query.Set("tags", strings.TrimSpace(input.Tags))
	}

	if input.Closed != nil {
		query.Set("status__is_closed", strconv.FormatBool(*input.Closed))
	}

	return nil
}

func entityFilters(query url.Values, input ListItemsInput, isCard, isIssue bool) ([]string, error) {
	if isCard {
		return cardFilters(query, input)
	}

	if isIssue {
		return []string{}, issueFilters(query, input)
	}

	return []string{}, taskFilters(query, input)
}

func (s *Server) countOnlyResult(ctx context.Context, endpoint string, query url.Values, input ListItemsInput, isCard, isIssue bool, filters []string) (*mcp.CallToolResult, any, error) {
	count, err := s.countItems(ctx, endpoint, query)
	if err != nil {
		return nil, nil, err
	}

	projectName := s.loadProjectName(ctx, input.ProjectID)
	return textResult(formatCount(itemCountLabel(isCard, isIssue), count, input.ProjectID, projectName, filters))
}

func (s *Server) listItems(ctx context.Context, _ *mcp.CallToolRequest, input ListItemsInput) (*mcp.CallToolResult, any, error) {
	entity := strings.ToLower(strings.TrimSpace(input.Entity))
	if isActivityEntity(entity) {
		return s.listActivity(ctx, ListActivityInput{
			ProjectID: intPtrOrNil(input.ProjectID),
			My:        input.My,
			Limit:     input.Limit,
			CardID:    input.CardID,
			IssueID:   input.IssueID,
			TaskID:    input.TaskID,
		})
	}

	if isMemberEntity(entity) {
		return s.listMembers(ctx, input)
	}

	endpoint, columns, isCard, isIssue, isProject, err := listEntityConfig(entity)
	if err != nil {
		return nil, nil, err
	}

	if isProject {
		return s.listProjects(ctx, endpoint, input)
	}

	if err := positive("project_id", input.ProjectID); err != nil {
		return nil, nil, err
	}

	columnKey := normalizeColumn(input.FilterColumn, columns)
	fetchAll := filterRequested(columnKey, input.FilterValue)

	query, paginated, err := listQuery(input.Page, input.PageSize, fetchAll)
	if err != nil {
		return nil, nil, err
	}

	query.Set("project", strconv.Itoa(input.ProjectID))

	if err := commonFilters(query, input); err != nil {
		return nil, nil, err
	}

	filters, err := entityFilters(query, input, isCard, isIssue)
	if err != nil {
		return nil, nil, err
	}

	if input.CountOnly != nil {
		if *input.CountOnly {
			return s.countOnlyResult(ctx, endpoint, query, input, isCard, isIssue, filters)
		}
	}

	data, meta, err := s.client.ListJSON(ctx, endpoint, query, paginated)
	if err != nil {
		return nil, nil, err
	}

	if fetchAll {
		return s.filteredResult(ctx, data, input, columnKey, isCard, isIssue)
	}

	if isCard {
		return textResult(formatCardsTable(data, meta))
	}

	if isIssue {
		priorities, severities := s.loadIssueValues(ctx, input.ProjectID)
		return textResult(formatIssuesTable(data, meta, priorities, severities))
	}

	return textResult(formatTasksTable(data, meta))
}

func isActivityEntity(entity string) bool {
	if entity == "activity" {
		return true
	}
	return entity == "activities"
}

func isMemberEntity(entity string) bool {
	switch entity {
	case "user", "users", "member", "members":
		return true
	default:
		return false
	}
}

func (s *Server) listMembers(ctx context.Context, input ListItemsInput) (*mcp.CallToolResult, any, error) {
	if err := positive("project_id", input.ProjectID); err != nil {
		return nil, nil, err
	}

	query, paginated, err := listQuery(input.Page, input.PageSize, false)
	if err != nil {
		return nil, nil, err
	}

	query.Set("project", strconv.Itoa(input.ProjectID))

	if input.CountOnly != nil {
		if *input.CountOnly {
			count, err := s.countItems(ctx, "/memberships", query)
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("📊 **Total de membros: %s**\n", formatInt(count)))
		}
	}

	data, meta, err := s.client.ListJSON(ctx, "/memberships", query, paginated)
	if err != nil {
		return nil, nil, err
	}

	return textResult(formatMembersTable(filterMembers(data, input.FilterValue), meta))
}

func filterMembers(data any, value string) any {
	term := strings.ToLower(strings.TrimSpace(value))
	if term == "" {
		return data
	}

	items, ok := data.([]any)
	if !ok {
		return data
	}

	out := make([]any, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}

		if matchesMemberQuery(m, term) {
			out = append(out, m)
		}
	}

	return out
}

func matchesMemberQuery(m map[string]any, term string) bool {
	for _, key := range []string{"full_name", "full_name_display", "username", "email", "role_name"} {
		if strings.Contains(strings.ToLower(displayValue(m[key])), term) {
			return true
		}
	}

	extra, ok := m["user_extra_info"].(map[string]any)
	if !ok {
		return false
	}

	for _, key := range []string{"full_name_display", "name", "username"} {
		if strings.Contains(strings.ToLower(nestedString(extra, key)), term) {
			return true
		}
	}

	return false
}

func filterRequested(columnKey, value string) bool {
	if columnKey == "" {
		return false
	}
	return strings.TrimSpace(value) != ""
}

func (s *Server) filteredResult(ctx context.Context, data any, input ListItemsInput, columnKey string, isCard, isIssue bool) (*mcp.CallToolResult, any, error) {
	filtered, total := filterRows(data, columnKey, input.FilterValue)

	slice, ok := filtered.([]any)
	if !ok {
		slice = []any{}
	}

	if len(slice) > DISPLAY_CAP {
		slice = slice[:DISPLAY_CAP]
	}

	footer := fmt.Sprintf("🔎 %d correspondências para %q (exibindo até %d).", total, input.FilterValue, DISPLAY_CAP)

	if isCard {
		return textResult(fmt.Sprintf("%s\n%s", formatCardsTable(slice, taiga.ResponseMeta{}), footer))
	}

	if isIssue {
		priorities, severities := s.loadIssueValues(ctx, input.ProjectID)
		return textResult(fmt.Sprintf("%s\n%s", formatIssuesTable(slice, taiga.ResponseMeta{}, priorities, severities), footer))
	}

	return textResult(fmt.Sprintf("%s\n%s", formatTasksTable(slice, taiga.ResponseMeta{}), footer))
}

func (s *Server) countItems(ctx context.Context, endpoint string, query url.Values) (int, error) {
	paged := url.Values{}
	for k, v := range query {
		paged[k] = v
	}
	paged.Set("page", "1")
	paged.Set("page_size", "1")

	if raw, meta, err := s.client.ListJSON(ctx, endpoint, paged, true); err == nil {
		if meta.Total != "" {
			total, perr := strconv.Atoi(strings.TrimSpace(meta.Total))
			if perr == nil {
				return total, nil
			}
		}

		if items, ok := raw.([]any); ok {
			return len(items), nil
		}
	}

	raw, _, err := s.client.ListJSON(ctx, endpoint, query, false)
	if err == nil {
		if items, ok := raw.([]any); ok {
			return len(items), nil
		}
	}

	return 0, nil
}

func itemKinds(entity string) (commentKind, attachKind string, isCard, isIssue, isTask bool, err error) {
	switch entity {
	case "userstory", "userstories", "card", "cards":
		return "userstory", "userstories", true, false, false, nil
	case "issue", "issues":
		return "issue", "issues", false, true, false, nil
	case "task", "tasks", "subtask":
		return "task", "tasks", false, false, true, nil
	default:
		return "", "", false, false, false, fmt.Errorf("entidade inválida: %q (use 'card', 'issue' ou 'task')", entity)
	}
}

func projectTarget(input GetInput) (string, url.Values, error) {
	if input.ProjectID != nil {
		if err := positive("project_id", *input.ProjectID); err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("/projects/%d", *input.ProjectID), url.Values{}, nil
	}

	return "/projects/by_slug", url.Values{"slug": []string{strings.TrimSpace(input.Slug)}}, nil
}

func projectActivityLimit(input GetInput) int {
	if input.ActivityLimit == nil {
		return DEFAULT_PROJECT_ACTIVES
	}

	if *input.ActivityLimit <= 0 {
		return DEFAULT_PROJECT_ACTIVES
	}

	if *input.ActivityLimit > MAX_PROJECT_ACTIVES {
		return MAX_PROJECT_ACTIVES
	}

	return *input.ActivityLimit
}

func (s *Server) getProject(ctx context.Context, input GetInput) (*mcp.CallToolResult, any, error) {
	hasProjectID := input.ProjectID != nil
	hasSlug := strings.TrimSpace(input.Slug) != ""
	if hasProjectID == hasSlug {
		return nil, nil, errors.New("informe exatamente um de project_id ou slug")
	}

	endpoint, query, err := projectTarget(input)
	if err != nil {
		return nil, nil, err
	}

	data, _, err := s.client.GetJSON(ctx, endpoint, query)
	if err != nil {
		return nil, nil, err
	}

	projectID := extractIntField(data, "id")
	if input.ProjectID != nil {
		projectID = *input.ProjectID
	}

	limit := projectActivityLimit(input)
	activities := s.recentProjectActivity(ctx, projectID, limit, input.SwimlaneID, input.StatusID, input.AssignedTo, input.Tags)
	return textResult(formatProject(data, activities))
}

func itemEndpoint(base string, input GetInput) (string, url.Values, error) {
	if input.ID != nil {
		if err := positive("id", *input.ID); err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("%s/%d", base, *input.ID), url.Values{}, nil
	}

	if err := positive("ref", *input.Ref); err != nil {
		return "", nil, err
	}

	if input.ProjectID == nil {
		return "", nil, errors.New("project_id é obrigatório quando ref for usado")
	}

	if err := positive("project_id", *input.ProjectID); err != nil {
		return "", nil, err
	}

	query := url.Values{}
	query.Set("ref", strconv.Itoa(*input.Ref))
	query.Set("project", strconv.Itoa(*input.ProjectID))
	return fmt.Sprintf("%s/by_ref", base), query, nil
}

func isProjectEntity(entity string) bool {
	if entity == "project" {
		return true
	}
	return entity == "projects"
}

func isInfoEntity(entity string) bool {
	if entity == "info" {
		return true
	}
	return entity == "me"
}

func (s *Server) get(ctx context.Context, _ *mcp.CallToolRequest, input GetInput) (*mcp.CallToolResult, any, error) {
	entity := strings.ToLower(strings.TrimSpace(input.Entity))

	if isProjectEntity(entity) {
		return s.getProject(ctx, input)
	}

	if isInfoEntity(entity) {
		return s.getInfo(ctx)
	}

	if (input.ID == nil) == (input.Ref == nil) {
		return nil, nil, errors.New("informe exatamente um de id ou ref")
	}

	base, _, _, err := itemBase(entity)
	if err != nil {
		return nil, nil, err
	}

	commentKind, attachKind, isCard, isIssue, isTask, err := itemKinds(entity)
	if err != nil {
		return nil, nil, err
	}

	endpoint, query, err := itemEndpoint(base, input)
	if err != nil {
		return nil, nil, err
	}

	data, _, err := s.client.GetJSON(ctx, endpoint, query)
	if err != nil {
		return nil, nil, err
	}

	comments := s.loadComments(ctx, commentKind, extractID(data))
	attachments := s.loadAttachmentNames(ctx, attachKind, extractIntField(data, "project"), extractID(data))

	if isTask {
		return textResult(formatTaskItem(data, comments, attachments))
	}

	subtasks := []string(nil)
	if isCard {
		subtasks = s.loadSubtasks(ctx, extractIntField(data, "project"), extractID(data))
	}

	priorities := map[int]string(nil)
	severities := map[int]string(nil)
	if isIssue {
		priorities, severities = s.loadIssueValues(ctx, extractIntField(data, "project"))
	}

	return textResult(formatDetailedItem(data, comments, attachments, subtasks, priorities, severities))
}

type resolvedItem struct {
	obj     map[string]any
	id      int
	version int
}

func (s *Server) fetchItem(ctx context.Context, base string, itemID, refValue, projectValue *int) (*resolvedItem, error) {
	if (itemID == nil) == (refValue == nil) {
		return nil, errors.New("informe exatamente um de id ou ref")
	}

	endpoint, query, err := itemEndpoint(base, GetInput{
		ID:        itemID,
		Ref:       refValue,
		ProjectID: projectValue,
	})
	if err != nil {
		return nil, err
	}

	raw, _, err := s.client.GetJSON(ctx, endpoint, query)
	if err != nil {
		return nil, err
	}

	id := extractID(raw)
	if id <= 0 {
		return nil, errors.New("não foi possível identificar o item")
	}

	version := extractIntField(raw, "version")
	if version <= 0 {
		return nil, errors.New("não foi possível obter a versão do item (campo version)")
	}

	obj, ok := raw.(map[string]any)
	if !ok {
		obj = map[string]any{}
	}
	return &resolvedItem{obj: obj, id: id, version: version}, nil
}

type tagEntry struct {
	raw  any
	name string
}

func tagEntries(value any) []tagEntry {
	items, ok := value.([]any)
	if !ok {
		return nil
	}

	entries := make([]tagEntry, 0, len(items))
	for _, item := range items {
		switch typed := item.(type) {
		case string:
			entries = append(entries, tagEntry{raw: typed, name: typed})
		case []any:
			if len(typed) == 0 {
				continue
			}
			entries = append(entries, tagEntry{raw: typed, name: displayValue(typed[0])})
		}
	}
	return entries
}

func tagIndex(entries []tagEntry, name string) int {
	for i, entry := range entries {
		if strings.EqualFold(strings.TrimSpace(entry.name), name) {
			return i
		}
	}
	return -1
}

func mergeTags(current any, add, remove []string) []any {
	entries := tagEntries(current)

	for _, name := range remove {
		tag := strings.TrimSpace(name)
		if tag == "" {
			continue
		}

		index := tagIndex(entries, tag)
		if index >= 0 {
			entries = append(entries[:index], entries[index+1:]...)
		}
	}

	for _, name := range add {
		tag := strings.TrimSpace(name)
		if tag == "" {
			continue
		}

		if tagIndex(entries, tag) >= 0 {
			continue
		}

		entries = append(entries, tagEntry{raw: tag, name: tag})
	}

	raw := make([]any, 0, len(entries))
	for _, entry := range entries {
		raw = append(raw, entry.raw)
	}
	return raw
}

func tagSummary(value any) string {
	entries := tagEntries(value)
	if len(entries) == 0 {
		return "nenhuma"
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.name)
	}
	return tagList(names)
}

func tagList(names []string) string {
	redacted := make([]string, 0, len(names))
	for _, name := range names {
		tag := strings.TrimSpace(name)
		if tag == "" {
			continue
		}
		redacted = append(redacted, redactText(tag))
	}
	return strings.Join(redacted, ", ")
}

func validateChange(input ChangeInput) error {
	if strings.TrimSpace(input.Comment) != "" {
		return nil
	}

	if input.StatusID != nil {
		return nil
	}

	if input.AssignedTo != nil {
		return nil
	}

	if input.AssignedUsers != nil {
		return nil
	}

	if len(input.AddTags) != 0 {
		return nil
	}

	if len(input.RemoveTags) != 0 {
		return nil
	}

	return errors.New("informe status_id, assigned_to, assigned_users, add_tags, remove_tags ou comment")
}

func tagsRequested(input ChangeInput) bool {
	if len(input.AddTags) != 0 {
		return true
	}
	return len(input.RemoveTags) != 0
}

func assignRequested(input ChangeInput) bool {
	if input.AssignedTo != nil {
		return true
	}
	return input.AssignedUsers != nil
}

func assigneeIDs(obj map[string]any) []int {
	raw, ok := obj["assigned_users"].([]any)
	if !ok {
		primary := displayInt(obj["assigned_to"])
		if primary <= 0 {
			return nil
		}
		return []int{primary}
	}

	ids := make([]int, 0, len(raw))
	for _, item := range raw {
		id := displayInt(item)
		if id <= 0 {
			continue
		}
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

func assigneeLabel(ids []int) string {
	if len(ids) > 1 {
		return "Responsáveis"
	}
	return "Responsável"
}

func assigneeSummary(obj map[string]any, ids []int) string {
	if len(ids) == 0 {
		return "ninguém"
	}

	name := redactName(resolveName(obj, "assigned_to"))
	primary := displayInt(obj["assigned_to"])

	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == primary {
			if name != "" {
				parts = append(parts, fmt.Sprintf("%s (%d)", name, id))
				continue
			}
		}
		parts = append(parts, fmt.Sprintf("%d", id))
	}
	return strings.Join(parts, ", ")
}

var attachmentRefPattern = regexp.MustCompile(`!?\[[^\]]*\]\([^)\s]*#_taiga-refresh=[A-Za-z]+:\d+\)`)

func stripAttachmentRefs(text string) string {
	return attachmentRefPattern.ReplaceAllString(text, "[anexo]")
}

func (s *Server) applyChange(ctx context.Context, kind, base string, input ChangeInput, idLabel string) (*mcp.CallToolResult, any, error) {
	if !s.allowAct {
		return nil, nil, errors.New("alterações desativadas: conceda TAIGA_ALLOW_ACT para liberar escritas")
	}

	if err := validateChange(input); err != nil {
		return nil, nil, err
	}

	if input.StatusID != nil {
		if err := positive("status_id", *input.StatusID); err != nil {
			return nil, nil, err
		}
	}

	if input.AssignedTo != nil {
		if err := positive("assigned_to", *input.AssignedTo); err != nil {
			return nil, nil, err
		}
	}

	item, err := s.fetchItem(ctx, base, input.ItemID, input.Ref, input.ProjectID)
	if err != nil {
		return nil, nil, err
	}

	beforeObj := item.obj
	oldStatus := translateStatus(resolveName(beforeObj, "status"))

	ref := displayInt(beforeObj["ref"])
	if ref == 0 {
		ref = item.id
	}

	subject := redactText(displayValue(beforeObj["subject"]))

	body := map[string]any{"version": item.version}
	if input.StatusID != nil {
		body["status"] = *input.StatusID
	}

	if input.AssignedTo != nil {
		body["assigned_to"] = *input.AssignedTo
	}

	if input.AssignedUsers != nil {
		body["assigned_users"] = input.AssignedUsers
		if input.AssignedTo == nil {
			body["assigned_to"] = nil
		}
	}

	tags := mergeTags(beforeObj["tags"], input.AddTags, input.RemoveTags)
	if tagsRequested(input) {
		body["tags"] = tags
	}

	comment := strings.TrimSpace(input.Comment)
	if comment != "" {
		if err := s.guard.Comment(stripAttachmentRefs(comment)); err != nil {
			return nil, nil, err
		}
		body["comment"] = comment
	}

	endpoint := fmt.Sprintf("%s/%d", base, item.id)

	after, _, err := s.client.PatchJSON(ctx, endpoint, nil, body)
	if err != nil {
		return nil, nil, err
	}

	afterObj, ok := after.(map[string]any)
	if !ok {
		afterObj = map[string]any{}
	}

	b := strings.Builder{}
	fmt.Fprintf(&b, "✅ %s #%d: **%s**\n\n", kind, ref, subject)

	if input.StatusID != nil {
		newStatus := translateStatus(resolveName(afterObj, "status"))
		fmt.Fprintf(&b, "- **Status:** %s → **%s**\n", oldStatus, newStatus)
	}

	if assignRequested(input) {
		ids := assigneeIDs(afterObj)
		fmt.Fprintf(&b, "- **%s:** %s\n", assigneeLabel(ids), assigneeSummary(afterObj, ids))
	}

	if len(input.AddTags) != 0 {
		fmt.Fprintf(&b, "- **Tags adicionadas:** %s\n", tagList(input.AddTags))
	}

	if len(input.RemoveTags) != 0 {
		fmt.Fprintf(&b, "- **Tags removidas:** %s\n", tagList(input.RemoveTags))
	}

	if tagsRequested(input) {
		fmt.Fprintf(&b, "- **Tags atuais:** %s\n", tagSummary(tags))
	}

	if comment != "" {
		b.WriteString("\n### 💬 Comentário publicado\n\n")
		b.WriteString(comment)
		b.WriteString("\n")

		if id := s.commentIDOf(ctx, historyPath(base), item.id, comment); id != "" {
			fmt.Fprintf(&b, "\n_(comment_id %s — use com action=edit_comment/delete_comment)_\n", id)
		}
	}

	fmt.Fprintf(&b, "- **%s:** %d\n", idLabel, item.id)
	return textResult(b.String())
}

func (s *Server) change(ctx context.Context, _ *mcp.CallToolRequest, input ChangeInput) (*mcp.CallToolResult, any, error) {
	base, kind, idLabel, err := itemBase(input.Entity)
	if err != nil {
		return nil, nil, err
	}

	action := strings.ToLower(strings.TrimSpace(input.Action))
	switch action {
	case "", "change":
		return s.applyChange(ctx, kind, base, input, idLabel)
	case "edit_comment", "delete_comment", "undelete_comment":
		return s.commentAction(ctx, base, input, action)
	default:
		return nil, nil, fmt.Errorf("action inválida: %q (use 'change', 'edit_comment', 'delete_comment' ou 'undelete_comment')", action)
	}
}

func historyPath(base string) string {
	switch base {
	case "/issues":
		return "issue"
	case "/tasks":
		return "task"
	default:
		return "userstory"
	}
}

func (s *Server) commentIDOf(ctx context.Context, kind string, itemID int, text string) string {
	query := url.Values{"type": []string{"comment"}}
	data, _, err := s.client.GetJSON(ctx, fmt.Sprintf("/history/%s/%d", kind, itemID), query)
	if err != nil {
		return ""
	}

	items, ok := data.([]any)
	if !ok {
		return ""
	}

	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}

		if displayValue(m["comment"]) != text {
			continue
		}

		if historyHidden(m) {
			continue
		}

		return displayValue(m["id"])
	}

	return ""
}

func (s *Server) commentAction(ctx context.Context, base string, input ChangeInput, action string) (*mcp.CallToolResult, any, error) {
	if !s.allowAct {
		return nil, nil, errors.New("alterações desativadas: conceda TAIGA_ALLOW_ACT para liberar escritas")
	}

	if input.CommentID == nil {
		return nil, nil, errors.New("comment_id é obrigatório para ações de comentário")
	}

	commentID := strings.TrimSpace(*input.CommentID)
	if commentID == "" {
		return nil, nil, errors.New("comment_id é obrigatório para ações de comentário")
	}

	item, err := s.fetchItem(ctx, base, input.ItemID, input.Ref, input.ProjectID)
	if err != nil {
		return nil, nil, err
	}

	body := any(nil)
	if action == "edit_comment" {
		comment := strings.TrimSpace(input.Comment)
		if comment == "" {
			return nil, nil, errors.New("comment é obrigatório para editar um comentário")
		}
		if err := s.guard.Comment(stripAttachmentRefs(comment)); err != nil {
			return nil, nil, err
		}
		body = map[string]any{"comment": comment}
	}

	query := url.Values{"id": []string{commentID}}
	endpoint := fmt.Sprintf("/history/%s/%d/%s", historyPath(base), item.id, action)
	if _, _, err := s.client.PostJSON(ctx, endpoint, query, body); err != nil {
		return nil, nil, err
	}

	ref := displayInt(item.obj["ref"])
	if ref == 0 {
		ref = item.id
	}

	label := map[string]string{
		"edit_comment":     "✏️ Comentário %s editado em %s #%d",
		"delete_comment":   "🗑️ Comentário %s apagado em %s #%d",
		"undelete_comment": "↩️ Comentário %s restaurado em %s #%d",
	}

	return textResult(fmt.Sprintf(label[action], commentID, historyPath(base), ref))
}

func itemBase(entity string) (base, kind, idLabel string, err error) {
	switch strings.ToLower(strings.TrimSpace(entity)) {
	case "userstory", "userstories", "card":
		return "/userstories", "Card", "card_id", nil
	case "issue", "issues":
		return "/issues", "Issue", "issue_id", nil
	case "task", "tasks", "subtask":
		return "/tasks", "Task", "task_id", nil
	default:
		return "", "", "", fmt.Errorf("entidade inválida: %q (use 'card', 'issue' ou 'task')", entity)
	}
}

type SearchInput struct {
	ProjectID *int   `json:"project_id,omitempty" jsonschema:"Project ID; required for scope=wiki and to narrow cards/issues/tasks"`
	Query     string `json:"query" jsonschema:"Text to search (case-insensitive) or ref number"`
	Limit     *int   `json:"limit,omitempty" jsonschema:"Max results (default 10, max 30)"`
	Scope     string `json:"scope,omitempty" jsonschema:"Comma-separated scopes: cards, issues, tasks, projects, wiki, comments (default cards,issues,tasks,projects)"`
	CardID    *int   `json:"card_id,omitempty" jsonschema:"Card id whose comments are searched (scope=comments)"`
	IssueID   *int   `json:"issue_id,omitempty" jsonschema:"Issue id whose comments are searched (scope=comments)"`
	TaskID    *int   `json:"task_id,omitempty" jsonschema:"Task id whose comments are searched (scope=comments)"`
}

func searchScopes(value string) []string {
	scopes := []string{}
	for _, part := range strings.Split(strings.ToLower(value), ",") {
		scope := strings.TrimSpace(part)
		if scope == "" {
			continue
		}
		scopes = append(scopes, scope)
	}

	if len(scopes) == 0 {
		return []string{"cards", "issues", "tasks", "projects"}
	}

	return scopes
}

func scopeEnabled(scopes []string, name string) bool {
	for _, scope := range scopes {
		if scope == name {
			return true
		}
	}
	return false
}

func intOrDash(value int) string {
	if value == 0 {
		return DASH
	}
	return strconv.Itoa(value)
}

func textOrDash(value string) string {
	if value == "" {
		return DASH
	}
	return value
}

type searchRow struct {
	kind     string
	id       string
	ref      int
	subject  string
	status   string
	assigned string
	project  string
}

func searchLimit(input SearchInput) int {
	if input.Limit == nil {
		return DEFAULT_SEARCH_LIMIT
	}

	if *input.Limit <= 0 {
		return DEFAULT_SEARCH_LIMIT
	}

	if *input.Limit > MAX_SEARCH_LIMIT {
		return MAX_SEARCH_LIMIT
	}

	return *input.Limit
}

func searchBuckets() []struct{ kind, scope, path string } {
	return []struct{ kind, scope, path string }{
		{"Card", "cards", "/userstories"},
		{"Issue", "issues", "/issues"},
		{"Task", "tasks", "/tasks"},
	}
}

func matchesQuery(m map[string]any, q string) bool {
	subject := strings.ToLower(displayValue(m["subject"]))
	refNo := displayValue(m["ref"])
	if strings.Contains(subject, q) {
		return true
	}
	return strings.EqualFold(refNo, q)
}

func (s *Server) searchBuckets(ctx context.Context, query url.Values, q string, limit int, scopes []string) []searchRow {
	rows := make([]searchRow, 0, limit)
	for _, bucket := range searchBuckets() {
		if !scopeEnabled(scopes, bucket.scope) {
			continue
		}

		if len(rows) >= limit {
			break
		}

		data, _, err := s.client.ListJSON(ctx, bucket.path, query, false)
		if err != nil {
			continue
		}

		items, ok := data.([]any)
		if !ok {
			continue
		}

		for _, item := range items {
			if len(rows) >= limit {
				break
			}

			m, ok := item.(map[string]any)
			if !ok {
				continue
			}

			if !matchesQuery(m, q) {
				continue
			}

			rows = append(rows, searchRow{
				kind:     bucket.kind,
				id:       displayValue(m["id"]),
				ref:      displayInt(m["ref"]),
				subject:  redactText(displayValue(m["subject"])),
				status:   translateStatus(resolveName(m, "status")),
				assigned: redactName(resolveName(m, "assigned_to")),
				project:  redactText(resolveName(m, "project")),
			})
		}
	}

	return rows
}

func formatSearchResult(rows []searchRow, rawQuery string, limit int) (*mcp.CallToolResult, any, error) {
	if len(rows) == 0 {
		return textResult(fmt.Sprintf("🔎 Nenhum resultado para %q.", rawQuery))
	}

	b := strings.Builder{}
	fmt.Fprintf(&b, "🔎 **%d resultado(s)** para %q\n\n", len(rows), rawQuery)
	b.WriteString("| Tipo | id | Ref | Assunto | Status | Responsável | Projeto |\n")
	b.WriteString("|------|----|-----|--------|--------|-------------|---------|\n")

	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s |\n",
			r.kind, textOrDash(r.id), intOrDash(r.ref), r.subject, textOrDash(r.status), textOrDash(r.assigned), textOrDash(r.project))
	}

	if len(rows) == limit {
		fmt.Fprintf(&b, "\n_(primeiros %d resultados; use taiga_get com o id para abrir)_\n", limit)
	}

	return textResult(b.String())
}

func (s *Server) searchProjects(ctx context.Context, q string, limit int) []searchRow {
	query := url.Values{"page_size": []string{strconv.Itoa(SEARCH_FETCH_LIMIT)}}
	data, _, err := s.client.ListJSON(ctx, "/projects", query, true)
	if err != nil {
		return nil
	}

	items, ok := data.([]any)
	if !ok {
		return nil
	}

	rows := make([]searchRow, 0, limit)
	for _, item := range items {
		if len(rows) >= limit {
			break
		}

		m, ok := item.(map[string]any)
		if !ok {
			continue
		}

		if !matchesProjectQuery(m, q) {
			continue
		}

		rows = append(rows, searchRow{
			kind:    "Projeto",
			id:      displayValue(m["id"]),
			subject: redactText(displayValue(m["name"])),
			project: stringOrEmpty(m["slug"]),
		})
	}

	return rows
}

func matchesProjectQuery(m map[string]any, q string) bool {
	for _, key := range []string{"name", "slug", "description"} {
		if strings.Contains(strings.ToLower(displayValue(m[key])), q) {
			return true
		}
	}
	return false
}

func (s *Server) searchWiki(ctx context.Context, projectID int, text string, limit int) ([]searchRow, error) {
	if projectID <= 0 {
		return nil, errors.New("scope=wiki exige project_id")
	}

	query := url.Values{
		"project": []string{strconv.Itoa(projectID)},
		"text":    []string{text},
	}

	data, _, err := s.client.GetJSON(ctx, "/search", query)
	if err != nil {
		return nil, err
	}

	obj, ok := data.(map[string]any)
	if !ok {
		return nil, errors.New("resposta de busca do Taiga inválida")
	}

	items, ok := obj["wikipages"].([]any)
	if !ok {
		return nil, nil
	}

	rows := make([]searchRow, 0, limit)
	for _, item := range items {
		if len(rows) >= limit {
			break
		}

		m, ok := item.(map[string]any)
		if !ok {
			continue
		}

		rows = append(rows, searchRow{
			kind:    "Wiki",
			id:      displayValue(m["id"]),
			subject: redactText(firstString(m, "slug", "title", "name")),
		})
	}

	return rows, nil
}

func (s *Server) searchComments(ctx context.Context, input SearchInput, q string, limit int) ([]searchRow, error) {
	base := ""
	itemID := 0

	if input.CardID != nil {
		base = "/userstories"
		itemID = *input.CardID
	}
	if input.IssueID != nil {
		base = "/issues"
		itemID = *input.IssueID
	}
	if input.TaskID != nil {
		base = "/tasks"
		itemID = *input.TaskID
	}

	if itemID <= 0 {
		return nil, errors.New("scope=comments exige card_id, issue_id ou task_id")
	}

	query := url.Values{"type": []string{"comment"}}
	endpoint := fmt.Sprintf("/history/%s/%d", historyPath(base), itemID)
	data, _, err := s.client.GetJSON(ctx, endpoint, query)
	if err != nil {
		return nil, err
	}

	items, ok := data.([]any)
	if !ok {
		return nil, nil
	}

	rows := make([]searchRow, 0, limit)
	for _, item := range items {
		if len(rows) >= limit {
			break
		}

		m, ok := item.(map[string]any)
		if !ok {
			continue
		}

		if historyHidden(m) {
			continue
		}

		if commentDeleted(m) {
			continue
		}

		text := displayValue(m["comment"])
		if !strings.Contains(strings.ToLower(text), q) {
			continue
		}

		rows = append(rows, searchRow{
			kind:     "Comentário",
			id:       displayValue(m["id"]),
			subject:  redactText(snippet(text, SNIPPET_CHARS)),
			assigned: redactName(resolveCommentAuthor(m)),
		})
	}

	return rows, nil
}

func snippet(text string, max int) string {
	value := strings.Join(strings.Fields(stripHTML(text)), " ")
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max]) + "…"
}

func (s *Server) search(ctx context.Context, _ *mcp.CallToolRequest, input SearchInput) (*mcp.CallToolResult, any, error) {
	raw := strings.TrimSpace(input.Query)
	q := strings.ToLower(raw)
	if q == "" {
		return nil, nil, errors.New("'query' é obrigatório")
	}

	projectID := 0
	if input.ProjectID != nil {
		if err := positive("project_id", *input.ProjectID); err != nil {
			return nil, nil, err
		}
		projectID = *input.ProjectID
	}

	query := url.Values{}
	if projectID > 0 {
		query.Set("project", strconv.Itoa(projectID))
	}

	limit := searchLimit(input)
	scopes := searchScopes(input.Scope)
	rows := s.searchBuckets(ctx, query, q, limit, scopes)

	if scopeEnabled(scopes, "projects") {
		rows = append(rows, s.searchProjects(ctx, q, limit)...)
	}

	if scopeEnabled(scopes, "wiki") {
		wiki, err := s.searchWiki(ctx, projectID, raw, limit)
		if err != nil {
			return nil, nil, err
		}
		rows = append(rows, wiki...)
	}

	if scopeEnabled(scopes, "comments") {
		comments, err := s.searchComments(ctx, input, q, limit)
		if err != nil {
			return nil, nil, err
		}
		rows = append(rows, comments...)
	}

	if len(rows) > limit {
		rows = rows[:limit]
	}

	return formatSearchResult(rows, raw, limit)
}

func (s *Server) listAttachments(ctx context.Context, endpoint string, input AttachmentInput) (*mcp.CallToolResult, any, error) {
	if err := positive("project_id", input.ProjectID); err != nil {
		return nil, nil, err
	}

	if err := positive("object_id", input.ObjectID); err != nil {
		return nil, nil, err
	}

	query := url.Values{
		"project":   []string{strconv.Itoa(input.ProjectID)},
		"object_id": []string{strconv.Itoa(input.ObjectID)},
	}

	data, _, err := s.client.ListJSON(ctx, fmt.Sprintf("%s/attachments", endpoint), query, false)
	if err != nil {
		return nil, nil, err
	}

	return textResult(formatAttachmentsTable(data))
}

func (s *Server) downloadAttachment(ctx context.Context, endpoint string, input AttachmentInput) (*mcp.CallToolResult, any, error) {
	if err := positive("attachment_id", input.AttachmentID); err != nil {
		return nil, nil, err
	}

	data, _, err := s.client.GetJSON(ctx, fmt.Sprintf("%s/attachments/%d", endpoint, input.AttachmentID), url.Values{})
	if err != nil {
		return nil, nil, err
	}

	attachment, ok := data.(map[string]any)
	if !ok {
		return nil, nil, errors.New("resposta do Taiga para o anexo não é um objeto JSON")
	}

	rawURL := firstString(attachment, "url", "attached_file", "file_url")
	if rawURL == "" {
		return nil, nil, errors.New("o anexo não contém uma URL de download")
	}

	filename := strings.TrimSpace(input.Filename)
	if filename == "" {
		filename = firstString(attachment, "name", "filename", "file_name", "attached_file")
	}

	result, err := s.client.Download(ctx, rawURL, filename, input.Path)
	if err != nil {
		return nil, nil, err
	}

	return textResult(formatDownload(result))
}

func (s *Server) deleteAttachment(ctx context.Context, endpoint string, input AttachmentInput) (*mcp.CallToolResult, any, error) {
	if !s.allowAct {
		return nil, nil, errors.New("exclusão desativada: conceda TAIGA_ALLOW_ACT para liberar escritas")
	}

	if err := positive("attachment_id", input.AttachmentID); err != nil {
		return nil, nil, err
	}

	if err := s.client.Delete(ctx, fmt.Sprintf("%s/attachments/%d", endpoint, input.AttachmentID), nil); err != nil {
		return nil, nil, err
	}

	return textResult(fmt.Sprintf("🗑️ Anexo %d removido.", input.AttachmentID))
}

func (s *Server) uploadAttachment(ctx context.Context, endpoint string, input AttachmentInput) (*mcp.CallToolResult, any, error) {
	if !s.allowAct {
		return nil, nil, errors.New("upload desativado: conceda TAIGA_ALLOW_ACT para liberar escritas")
	}

	if err := positive("project_id", input.ProjectID); err != nil {
		return nil, nil, err
	}

	if err := positive("object_id", input.ObjectID); err != nil {
		return nil, nil, err
	}

	path, size, err := s.guard.Attachment(input.SourcePath, input.Description)
	if err != nil {
		return nil, nil, err
	}

	fields := map[string]string{
		"object_id": strconv.Itoa(input.ObjectID),
		"project":   strconv.Itoa(input.ProjectID),
	}

	description := strings.TrimSpace(input.Description)
	if description != "" {
		fields["description"] = description
	}

	if input.FromComment {
		fields["from_comment"] = "true"
	}

	data, _, err := s.client.Upload(ctx, fmt.Sprintf("%s/attachments", endpoint), fields, "attached_file", path)
	if err != nil {
		return nil, nil, fmt.Errorf("envio do anexo recusado (endpoint %s/attachments, campos enviados: object_id, project): %w", endpoint, err)
	}

	return textResult(formatUpload(path, size, data))
}

func (s *Server) attachment(ctx context.Context, _ *mcp.CallToolRequest, input AttachmentInput) (*mcp.CallToolResult, any, error) {
	endpoint, err := attachmentEndpoint(input.Entity)
	if err != nil {
		return nil, nil, err
	}

	switch strings.ToLower(strings.TrimSpace(input.Action)) {
	case "list":
		return s.listAttachments(ctx, endpoint, input)
	case "download":
		return s.downloadAttachment(ctx, endpoint, input)
	case "upload":
		return s.uploadAttachment(ctx, endpoint, input)
	case "delete":
		return s.deleteAttachment(ctx, endpoint, input)
	default:
		return nil, nil, errors.New("action deve ser 'list', 'download', 'upload' ou 'delete'")
	}
}

func attachmentEndpoint(entity string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(entity)) {
	case "userstory", "user_story", "card", "cards":
		return "/userstories", nil
	case "issue", "issues":
		return "/issues", nil
	case "task", "tasks", "subtask", "subtasks":
		return "/tasks", nil
	default:
		return "", errors.New("entity deve ser userstory, issue ou task")
	}
}

func nestedString(m map[string]any, key string) string {
	v, ok := m[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(v)
}

func firstString(object map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := object[key]
		if !ok {
			continue
		}

		switch typed := value.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				return strings.TrimSpace(typed)
			}
		case map[string]any:
			for _, nestedKey := range []string{"url", "name", "filename"} {
				nested := nestedString(typed, nestedKey)
				if nested != "" {
					return nested
				}
			}
		}
	}
	return ""
}

func paging(page, pageSize *int) (url.Values, bool, error) {
	query := url.Values{}
	if page != nil {
		if err := positive("page", *page); err != nil {
			return nil, false, err
		}
		query.Set("page", strconv.Itoa(*page))
	}

	if pageSize != nil {
		if *pageSize < 1 {
			return nil, false, errors.New("page_size deve estar entre 1 e 1000")
		}
		if *pageSize > MAX_PAGE_SIZE {
			return nil, false, errors.New("page_size deve estar entre 1 e 1000")
		}
		query.Set("page_size", strconv.Itoa(*pageSize))
	}

	paginatedRequest := page != nil
	if !paginatedRequest {
		paginatedRequest = pageSize != nil
	}

	return query, paginatedRequest, nil
}

func positive(name string, value int) error {
	if value < 1 {
		return fmt.Errorf("%s deve ser maior que zero", name)
	}
	return nil
}

func textResult(text string) (*mcp.CallToolResult, any, error) {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
	}, nil, nil
}

func listQuery(page, pageSize *int, fetchAll bool) (url.Values, bool, error) {
	if fetchAll {
		return paging(nil, nil)
	}

	effectivePageSize := pageSize
	if page == nil {
		if pageSize == nil {
			d := DEFAULT_LIST_LIMIT
			effectivePageSize = &d
		}
	}

	return paging(page, effectivePageSize)
}

func normalizeColumn(name string, allowed map[string]string) string {
	key, ok := allowed[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return ""
	}
	return key
}

func filterRows(data any, columnKey, value string) (any, int) {
	items, ok := data.([]any)
	if !ok {
		return data, 0
	}

	needle := strings.ToLower(strings.TrimSpace(value))
	out := make([]any, 0, len(items))
	for _, it := range items {
		row, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if strings.Contains(strings.ToLower(displayValue(row[columnKey])), needle) {
			out = append(out, it)
		}
	}

	return out, len(out)
}

func cardColumns() map[string]string {
	return map[string]string{
		"id":            "id",
		"ref":           "ref",
		"assunto":       "subject",
		"subject":       "subject",
		"status":        "status",
		"bloqueado":     "is_blocked",
		"is_blocked":    "is_blocked",
		"responsável":   "assigned_to",
		"responsavel":   "assigned_to",
		"assigned_to":   "assigned_to",
		"fechado":       "is_closed",
		"is_closed":     "is_closed",
		"modificado":    "modified_date",
		"modificado em": "modified_date",
		"modified_date": "modified_date",
	}
}

func issueColumns() map[string]string {
	return map[string]string{
		"id":            "id",
		"ref":           "ref",
		"assunto":       "subject",
		"subject":       "subject",
		"status":        "status",
		"responsável":   "assigned_to",
		"responsavel":   "assigned_to",
		"assigned_to":   "assigned_to",
		"prioridade":    "priority",
		"priority":      "priority",
		"severidade":    "severity",
		"severity":      "severity",
		"fechado":       "is_closed",
		"is_closed":     "is_closed",
		"modificado":    "modified_date",
		"modificado em": "modified_date",
		"modified_date": "modified_date",
	}
}

func taskColumns() map[string]string {
	return map[string]string{
		"id":            "id",
		"ref":           "ref",
		"assunto":       "subject",
		"subject":       "subject",
		"status":        "status",
		"responsável":   "assigned_to",
		"responsavel":   "assigned_to",
		"assigned_to":   "assigned_to",
		"fechado":       "is_closed",
		"is_closed":     "is_closed",
		"modificado":    "modified_date",
		"modificado em": "modified_date",
		"modified_date": "modified_date",
	}
}

func extractID(data any) int {
	return extractIntField(data, "id")
}

func (s *Server) loadComments(ctx context.Context, kind string, id int) []commentView {
	if id == 0 {
		return nil
	}

	endpoint := fmt.Sprintf("/history/%s/%d", kind, id)
	raw, _, err := s.client.GetJSON(ctx, endpoint, url.Values{})
	if err != nil {
		return nil
	}

	items, ok := raw.([]any)
	if !ok {
		return nil
	}

	out := make([]commentView, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}

		if historyHidden(m) {
			continue
		}

		if commentDeleted(m) {
			continue
		}

		text := strings.TrimSpace(displayValue(m["comment"]))
		if text == "" {
			continue
		}

		out = append(out, commentView{
			id:     displayValue(m["id"]),
			author: resolveCommentAuthor(m),
			date:   displayValue(m["created_at"]),
			text:   text,
		})
	}
	return out
}

func resolveCommentAuthor(m map[string]any) string {
	extra, ok := m["user_extra_info"].(map[string]any)
	if ok {
		for _, key := range []string{"full_name_display", "username", "name"} {
			v := nestedString(extra, key)
			if v != "" {
				return v
			}
		}
	}
	return displayValue(m["user"])
}

func (s *Server) loadLastAction(ctx context.Context, kind string, id int) string {
	if id == 0 {
		return ""
	}

	endpoint := fmt.Sprintf("/history/%s/%d", historyKind(kind), id)
	raw, _, err := s.client.GetJSON(ctx, endpoint, url.Values{})
	if err != nil {
		return ""
	}

	items, ok := raw.([]any)
	if !ok {
		return ""
	}

	if len(items) == 0 {
		return ""
	}

	latest, ok := items[len(items)-1].(map[string]any)
	if !ok {
		return ""
	}

	userName := redactName(resolveCommentAuthor(latest))
	if userName == "" {
		userName = DASH
	}

	if commentDeleted(latest) {
		return fmt.Sprintf("🗑️ %s apagou um comentário", userName)
	}

	comment := strings.TrimSpace(displayValue(latest["comment"]))
	if comment != "" {
		return fmt.Sprintf("💬 %s comentou", userName)
	}

	diff, ok := latest["diff"].(map[string]any)
	if ok {
		return summarizeHistoryDiff(diff)
	}

	return "📝 Modificado"
}

func historyFieldLabel(field string) string {
	labels := map[string]string{
		"status": "o status", "assigned_to": "o responsável",
		"assigned_users": "os responsáveis", "swimlane": "a baia",
		"tags": "as tags", "description": "a descrição",
		"description_html": "a descrição", "subject": "o assunto",
		"attachments": "um anexo", "due_date": "a data de vencimento",
		"milestone": "o marco", "points": "os pontos",
	}
	return labels[field]
}

func historyFieldAction(field, label, value string) string {
	switch field {
	case "attachments":
		return "adicionou um anexo"
	case "subject":
		return "alterou o assunto"
	default:
		newValue := value
		if field == "status" {
			newValue = translateStatus(value)
		}
		if newValue != "" {
			return fmt.Sprintf("alterou %s para %s", label, redactText(newValue))
		}
		return fmt.Sprintf("alterou %s", label)
	}
}

func summarizeHistoryDiff(diff map[string]any) string {
	fields := make([]string, 0, len(diff))
	descriptionChanged := false

	for field, value := range diff {
		label := historyFieldLabel(field)
		if label == "" {
			continue
		}

		if field == "description" {
			descriptionChanged = true
			continue
		}

		if field == "description_html" {
			descriptionChanged = true
			continue
		}

		fields = append(fields, historyFieldAction(field, label, historyNewValue(value)))
	}

	if descriptionChanged {
		fields = append(fields, "alterou a descrição")
	}

	if len(fields) == 0 {
		return "📝 Atualizou o card"
	}

	return fmt.Sprintf("✏️ %s", strings.Join(fields, "; "))
}

func historyNewValue(value any) string {
	switch typed := value.(type) {
	case map[string]any:
		for _, key := range []string{"to", "new", "new_value", "value"} {
			candidate := displayValue(typed[key])
			if candidate != "" {
				return candidate
			}
		}
	case []any:
		if len(typed) > 1 {
			return displayValue(typed[len(typed)-1])
		}
	default:
		return displayValue(value)
	}
	return ""
}

func loadIssueNames(ctx context.Context, s *Server, projectID int, endpoint string) map[int]string {
	names := map[int]string{}
	if projectID == 0 {
		return names
	}

	target := fmt.Sprintf("/projects/%d%s", projectID, endpoint)
	raw, _, err := s.client.GetJSON(ctx, target, url.Values{})
	if err != nil {
		return names
	}

	items, ok := raw.([]any)
	if !ok {
		return names
	}

	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		id := displayInt(m["id"])
		if id > 0 {
			names[id] = strings.TrimSpace(displayValue(m["name"]))
		}
	}

	return names
}

func (s *Server) loadIssueValues(ctx context.Context, projectID int) (map[int]string, map[int]string) {
	priorities := loadIssueNames(ctx, s, projectID, "/issue-priorities")
	severities := loadIssueNames(ctx, s, projectID, "/issue-severities")
	return priorities, severities
}

func extractIntField(data any, key string) int {
	m, ok := data.(map[string]any)
	if !ok {
		return 0
	}

	f, ok := m[key].(float64)
	if !ok {
		return 0
	}

	return int(f)
}

func (s *Server) loadSubtasks(ctx context.Context, project, object int) []string {
	if project <= 0 {
		return nil
	}
	if object <= 0 {
		return nil
	}

	query := url.Values{
		"project":    []string{strconv.Itoa(project)},
		"user_story": []string{strconv.Itoa(object)},
	}

	raw, _, err := s.client.ListJSON(ctx, "/tasks", query, false)
	if err != nil {
		return nil
	}

	items, ok := raw.([]any)
	if !ok {
		return nil
	}

	return formatSubtaskItems(items)
}

func formatSubtaskItems(items []any) []string {
	lines := make([]string, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}

		subject := redactText(displayValue(m["subject"]))
		if subject == "" {
			continue
		}

		prefix := itemPrefix(displayValue(m["id"]), displayValue(m["ref"]))
		status := translateStatus(resolveName(m, "status"))
		assigned := redactName(resolveName(m, "assigned_to"))

		parts := []string{}
		if prefix != "" {
			parts = append(parts, prefix)
		}
		parts = append(parts, subject)
		if status != "" {
			parts = append(parts, status)
		}
		if assigned != "" {
			parts = append(parts, assigned)
		}

		lines = append(lines, fmt.Sprintf("- %s", strings.Join(parts, " — ")))
	}
	return lines
}

func (s *Server) loadAttachmentNames(ctx context.Context, kind string, project, object int) []string {
	if project == 0 {
		return nil
	}
	if object == 0 {
		return nil
	}

	query := url.Values{
		"project":   []string{strconv.Itoa(project)},
		"object_id": []string{strconv.Itoa(object)},
	}

	raw, _, err := s.client.ListJSON(ctx, fmt.Sprintf("%s/attachments", kind), query, false)
	if err != nil {
		return nil
	}

	items, ok := raw.([]any)
	if !ok {
		return nil
	}

	names := make([]string, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}

		name := strings.TrimSpace(displayValue(m["name"]))
		if name == "" {
			continue
		}

		prefix := ""
		id := displayValue(m["id"])
		if id != "" {
			prefix = fmt.Sprintf("[%s] ", id)
		}

		desc := strings.TrimSpace(displayValue(m["description"]))
		if desc != "" {
			names = append(names, fmt.Sprintf("%s%s — %s", prefix, name, desc))
		}
		if desc == "" {
			names = append(names, fmt.Sprintf("%s%s", prefix, name))
		}
	}

	return names
}

func (s *Server) loadProjectName(ctx context.Context, projectID int) string {
	if projectID <= 0 {
		return ""
	}

	endpoint := fmt.Sprintf("/projects/%d", projectID)
	proj, _, err := s.client.GetJSON(ctx, endpoint, url.Values{})
	if err != nil {
		return ""
	}

	m, ok := proj.(map[string]any)
	if !ok {
		return ""
	}

	return displayValue(m["name"])
}
