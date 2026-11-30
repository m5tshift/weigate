locals {
  gib = 1073741824

  # One file per unique URL: the Talos nodes may share an ISO.
  iso_urls_unique = toset(values(var.iso_urls))
  iso_file        = { for u in local.iso_urls_unique : u => "${var.iso_dir}\\${substr(sha1(u), 0, 12)}.iso" }

  # VMs booted from the Debian cloud image with a NoCloud seed (lb-*): name => IPv4 address.
  cloud_vms = var.cloud_init == null ? {} : var.cloud_init.addresses

  debian_image_vhdx = "${var.iso_dir}\\${trimsuffix(basename(var.debian_image.url), ".tar.xz")}.vhdx"

  disks = merge([
    for name, vm in var.vms : {
      for i, size in vm.disks : "${name}-${i}" => {
        vm   = name
        path = "${var.vhd_path}\\${name}-${i}.vhdx"
        size = size * local.gib
        # The system disk of a cloud VM is a copy of the prepared Debian image.
        from_image = i == 0 && contains(keys(local.cloud_vms), name)
      }
    }
  ]...)

  seed_files = {
    for name, address in local.cloud_vms : name => {
      meta_data = yamlencode({ "instance-id" = "${name}-01", "local-hostname" = name })
      user_data = "#cloud-config\n${yamlencode({
        hostname         = name
        manage_etc_hosts = true
        users = [
          "default",
          {
            name                = var.cloud_init.user
            groups              = ["sudo"]
            shell               = "/bin/bash"
            sudo                = "ALL=(ALL) NOPASSWD:ALL"
            ssh_authorized_keys = [var.cloud_init.ssh_public_key]
          },
        ]
      })}"
      network_config = yamlencode({
        version = 2
        ethernets = {
          eth0 = {
            match     = { macaddress = join(":", regexall("..", lower(var.vms[name].mac))) }
            set-name  = "eth0"
            dhcp4     = false
            addresses = ["${address}/${var.cloud_init.prefix_length}"]
            routes    = [{ to = "default", via = var.cloud_init.gateway }]
            nameservers = {
              addresses = length(var.cloud_init.dns) > 0 ? var.cloud_init.dns : [var.cloud_init.gateway]
            }
          }
        }
      })
    }
  }
}
