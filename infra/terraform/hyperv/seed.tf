# NoCloud seed for cloud VMs: ISO with volume label CIDATA (cloud-init matches cidata/CIDATA case-insensitively)
# and files user-data, meta-data, network-config, built by the provider on the host.
data "archive_file" "seed" {
  for_each    = local.seed_files
  type        = "zip"
  output_path = "${path.module}/.terraform/seed-${each.key}.zip"

  source {
    filename = "user-data"
    content  = each.value.user_data
  }
  source {
    filename = "meta-data"
    content  = each.value.meta_data
  }
  source {
    filename = "network-config"
    content  = each.value.network_config
  }
}

resource "hyperv_iso_image" "seed" {
  for_each = local.seed_files

  volume_name               = "CIDATA"
  iso_file_system_type      = "iso9660|joliet"
  source_zip_file_path      = data.archive_file.seed[each.key].output_path
  source_zip_file_path_hash = data.archive_file.seed[each.key].output_sha256
  destination_iso_file_path = "${var.iso_dir}\\${each.key}-seed.iso"
  destination_zip_file_path = "${var.iso_dir}\\${each.key}-seed.zip"

  depends_on = [terraform_data.host_dirs]
}
