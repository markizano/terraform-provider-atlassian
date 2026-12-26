data "atlassian_jira_custom_fields" "all" {}

# Fields that look safe to clean up: not locked, on no screen, and with no
# recorded use. The provider still checks each one before it deletes it.
output "unused_custom_fields" {
  value = {
    for field in data.atlassian_jira_custom_fields.all.fields : field.id => field.name
    if !field.is_locked && field.screens_count == 0 && field.last_used == null
  }
}
