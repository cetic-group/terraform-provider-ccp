# A backup bucket and its scoped S3 key: the only way to write to it
# from an API key of scope `write`, since IAM denies it the tenant master key
# (see the note of `ccp_object_bucket`).

terraform {
  required_providers {
    ccp = {
      source  = "cetic-group/ccp"
      version = "~> 7.0"
    }
  }
}

resource "ccp_object_bucket" "backup" {
  name   = "ocohi-backup"
  region = "RNN"
}

resource "ccp_bucket_key" "backup_writer" {
  bucket_id       = ccp_object_bucket.backup.id
  label           = "ocohi-backup-writer"
  access_level    = "readwrite"
  expires_in_days = 365
}

# `s3_bucket_name` differs from the displayed name: it is the one external
# tools expect (Terraform backend, aws cli, boto3).
output "s3" {
  value = {
    endpoint = ccp_bucket_key.backup_writer.endpoint_url
    bucket   = ccp_bucket_key.backup_writer.s3_bucket_name
    access   = ccp_bucket_key.backup_writer.access_key
  }
  sensitive = true
}
