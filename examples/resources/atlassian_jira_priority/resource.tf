# Reuse the icon of a priority that Jira already has.
data "atlassian_jira_priority" "high" {
  name = "High"
}

resource "atlassian_jira_priority" "example" {
  name         = "Blocker"
  description  = "Stops everyone until it is fixed."
  status_color = "#FF5630"
  avatar_id    = data.atlassian_jira_priority.high.avatar_id
}
