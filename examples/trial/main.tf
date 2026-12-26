# Creates one of each kind of object a Jira cleanup or migration needs, all
# new and all named with var.prefix, so nothing that exists is touched. No
# project uses them.
#
# Credentials come from ATLASSIAN_URL, ATLASSIAN_USER and ATLASSIAN_TOKEN.

terraform {
  required_providers {
    atlassian = {
      # Not in the Terraform Registry. A dev_overrides entry for this name in
      # the Terraform CLI configuration points it at a local build.
      source = "markizano/atlassian"
    }
  }
}

variable "prefix" {
  description = "Starts the name of everything this creates."
  type        = string
  default     = "tf-trial"
}

locals {
  workflow = yamldecode(file("${path.module}/workflow.yml"))
}

resource "atlassian_jira_status" "trial" {
  for_each = local.workflow.statuses

  name            = "${var.prefix} ${each.key}"
  status_category = each.value
}

resource "atlassian_jira_workflow" "trial" {
  name     = "${var.prefix} workflow"
  statuses = [for name in keys(local.workflow.statuses) : atlassian_jira_status.trial[name].id]

  transitions = {
    for number, transition in local.workflow.transitions : number => {
      name = transition.name
      type = transition.type
      from = try([for name in transition.from : atlassian_jira_status.trial[name].id], null)
      to   = atlassian_jira_status.trial[transition.to].id
    }
  }
}

resource "atlassian_jira_workflow_scheme" "trial" {
  name             = "${var.prefix} workflow scheme"
  default_workflow = atlassian_jira_workflow.trial.name
}

resource "atlassian_jira_issue_type" "trial" {
  name = "${var.prefix} type"
  type = "standard"
}

resource "atlassian_jira_custom_field" "trial" {
  name         = "${var.prefix} field"
  type         = "com.atlassian.jira.plugin.system.customfieldtypes:textfield"
  searcher_key = "com.atlassian.jira.plugin.system.customfieldtypes:textsearcher"
}

resource "atlassian_jira_field_scheme" "trial" {
  name = "${var.prefix} field scheme"

  fields = {
    (atlassian_jira_custom_field.trial.id) = {}
  }
}

resource "atlassian_jira_priority" "trial" {
  name         = "${var.prefix} priority"
  status_color = "#FF5630"
}

resource "atlassian_jira_resolution" "trial" {
  name = "${var.prefix} resolution"
}

data "atlassian_jira_custom_fields" "all" {}

# Cleanup candidates: not locked, on no screen, and with no recorded use.
output "unused_custom_fields" {
  value = {
    for field in data.atlassian_jira_custom_fields.all.fields : field.id => field.name
    if !field.is_locked && field.screens_count == 0 && field.last_used == null
  }
}
