# Every apply submits a new version of the whole document, live immediately.
# The previous version stays readable but stops being the active one.
resource "cbws_service_management_service_config" "compute" {
  service = "compute.cbws.cloud"

  metric {
    metric_id    = "read-calls"
    display_name = "Read API calls"
    kind         = "DELTA"
  }
  metric {
    metric_id    = "write-calls"
    display_name = "Write API calls"
    kind         = "DELTA"
  }

  # Billed per machine type: a running machine reports 1, and resource
  # accounting turns those reports into machine-hours, hence the unit "h".
  metric {
    metric_id                = "g4.2"
    display_name             = "g4.2 machine-hour"
    kind                     = "CURRENT"
    monitored_resource_types = ["compute.cbws.cloud/Machine"]
    unit                     = "h"
  }

  # Every method without a rule of its own costs one read.
  metric_rule {
    selector = "*"
    metric_cost {
      metric = "services/compute.cbws.cloud/metrics/read-calls"
      cost   = 1
    }
  }
  metric_rule {
    selector = "cbws.compute.v1alpha1.ComputeService.CreateMachine"
    metric_cost {
      metric = "services/compute.cbws.cloud/metrics/write-calls"
      cost   = 1
    }
  }

  # A rate limit, since it has a duration: 1200 reads per minute.
  quota_limit {
    metric        = "services/compute.cbws.cloud/metrics/read-calls"
    default_limit = 1200
    duration      = "60s"
  }

  monitored_resource {
    type         = "compute.cbws.cloud/Machine"
    display_name = "Machine"

    label {
      key = "zone"
    }
  }

  # Only metrics named here are billed.
  billing {
    consumer_destination {
      monitored_resource = "compute.cbws.cloud/Machine"
      metric             = ["services/compute.cbws.cloud/metrics/g4.2"]
    }
  }
}
