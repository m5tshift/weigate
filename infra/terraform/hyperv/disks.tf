resource "hyperv_vhd" "disk" {
  for_each = local.disks

  path = each.value.path
  # Disks from the image take their size from it: size and vhd_type conflict with source.
  size     = each.value.from_image ? null : each.value.size
  vhd_type = each.value.from_image ? null : "Dynamic"
  source   = each.value.from_image ? local.debian_image_vhdx : null

  depends_on = [terraform_data.host_dirs, terraform_data.debian_image]
}
