# Plan-only tests with a mocked provider: no Hyper-V host is contacted.
mock_provider "hyperv" {}
mock_provider "archive" {}

variables {
  winrm_host     = "stand.invalid"
  winrm_password = "x"
  iso_urls = {
    "talos-cp-1" = "https://factory.example/image/cp1/metal-amd64.iso"
    "talos-w-1"  = "https://factory.example/image/w1/metal-amd64.iso"
  }
  cloud_init = null
  iso_dir    = "D:\\ISO"
  vms = {
    "talos-cp-1" = { vcpu = 2, ram_gb = 3, disks = [20], mac = "020000000001" }
    "talos-w-1"  = { vcpu = 6, ram_gb = 14, disks = [20, 50], mac = "020000000002" }
  }
}

run "minimal" {
  command = plan

  assert {
    condition     = toset(keys(hyperv_machine_instance.vm)) == toset(["talos-cp-1", "talos-w-1"])
    error_message = "minimal: expected talos-cp-1 and talos-w-1"
  }
  assert {
    condition     = length(hyperv_vhd.disk) == 3
    error_message = "minimal: expected 3 VHDX"
  }
  assert {
    condition     = hyperv_machine_instance.vm["talos-w-1"].memory_startup_bytes == 14 * 1073741824 && hyperv_machine_instance.vm["talos-w-1"].processor_count == 6
    error_message = "minimal: talos-w-1 must have 14 GiB and 6 vCPU"
  }
  assert {
    condition     = hyperv_network_switch.external.switch_type == "External"
    error_message = "switch must be External"
  }
  assert {
    condition = alltrue([
      for vm in values(hyperv_machine_instance.vm) :
      vm.generation == 2 && vm.static_memory && vm.automatic_start_action == "Start" &&
      vm.vm_firmware[0].enable_secure_boot == "Off"
    ])
    error_message = "all VMs: generation 2, static memory, autostart, Secure Boot off"
  }
  assert {
    condition = alltrue([
      for vm in values(hyperv_machine_instance.vm) :
      vm.vm_firmware[0].boot_order[0].boot_type == "HardDiskDrive" && vm.vm_firmware[0].boot_order[1].boot_type == "DvdDrive" &&
      length(vm.vm_firmware[0].boot_order) == 2 && length(vm.dvd_drives) == 1
    ])
    error_message = "boot order must be disk, then DVD"
  }
  assert {
    condition = alltrue([
      for k, vm in hyperv_machine_instance.vm :
      vm.network_adaptors[0].dynamic_mac_address == false && vm.network_adaptors[0].static_mac_address == var.vms[k].mac
    ])
    error_message = "MAC addresses must be static and equal to the variable"
  }
  assert {
    condition     = length(terraform_data.iso) == 2
    error_message = "minimal: one ISO download per unique URL"
  }
}

run "full" {
  command = plan

  variables {
    vms = {
      "talos-cp-1" = { vcpu = 2, ram_gb = 3, disks = [20], mac = "020000000001" }
      "talos-w-1"  = { vcpu = 3, ram_gb = 7.5, disks = [20, 50], mac = "020000000002" }
      "talos-w-2"  = { vcpu = 3, ram_gb = 7.5, disks = [20, 50], mac = "020000000003" }
      "talos-w-3"  = { vcpu = 3, ram_gb = 7.5, disks = [20, 50], mac = "020000000004" }
      "lb-1"       = { vcpu = 1, ram_gb = 0.5, disks = [10], mac = "020000000005" }
      "lb-2"       = { vcpu = 1, ram_gb = 0.5, disks = [10], mac = "020000000006" }
    }
    iso_urls = {
      "talos-cp-1" = "https://factory.example/image/cp1/metal-amd64.iso"
      "talos-w-1"  = "https://factory.example/image/w1/metal-amd64.iso"
      "talos-w-2"  = "https://factory.example/image/w2/metal-amd64.iso"
      "talos-w-3"  = "https://factory.example/image/w3/metal-amd64.iso"
    }
    cloud_init = {
      ssh_public_key = "ssh-ed25519 AAAAtest test@example"
      gateway        = "192.0.2.1"
      addresses      = { "lb-1" = "192.0.2.15", "lb-2" = "192.0.2.16" }
    }
  }

  assert {
    condition     = toset(keys(hyperv_machine_instance.vm)) == toset(["talos-cp-1", "talos-w-1", "talos-w-2", "talos-w-3", "lb-1", "lb-2"])
    error_message = "full: expected 6 VMs including lb-1 and lb-2"
  }
  assert {
    condition     = length(hyperv_vhd.disk) == 9
    error_message = "full: expected 9 VHDX"
  }
  assert {
    condition     = hyperv_machine_instance.vm["lb-1"].memory_startup_bytes == 536870912 && hyperv_machine_instance.vm["talos-w-2"].memory_startup_bytes == 8053063680
    error_message = "full: memory of lb (0.5 GiB) and workers (7.5 GiB)"
  }
  assert {
    condition = alltrue([
      for vm in values(hyperv_machine_instance.vm) :
      vm.vm_firmware[0].boot_order[0].boot_type == "HardDiskDrive" && vm.vm_firmware[0].boot_order[1].boot_type == "DvdDrive"
    ])
    error_message = "boot order must be disk, then DVD"
  }
  assert {
    condition     = length(distinct([for vm in values(hyperv_machine_instance.vm) : vm.network_adaptors[0].static_mac_address])) == 6
    error_message = "full: six distinct static MACs"
  }
  assert {
    condition     = length(terraform_data.iso) == 4
    error_message = "full: one Talos ISO download per node, none for lb"
  }
  assert {
    condition     = length(terraform_data.debian_image) == 1 && length(hyperv_iso_image.seed) == 2
    error_message = "full: one base image preparation and one seed ISO per lb"
  }
  assert {
    condition = (
      hyperv_vhd.disk["lb-1-0"].source == "D:\\ISO\\debian-13-genericcloud-amd64-20261130-2678.vhdx" &&
      hyperv_vhd.disk["talos-cp-1-0"].source == null
    )
    error_message = "full: the lb system disk is copied from the prepared image, Talos disks are empty"
  }
  assert {
    condition     = hyperv_iso_image.seed["lb-1"].volume_name == "CIDATA" && hyperv_iso_image.seed["lb-1"].destination_iso_file_path == "D:\\ISO\\lb-1-seed.iso"
    error_message = "full: the seed ISO is labelled CIDATA"
  }
  assert {
    condition     = hyperv_machine_instance.vm["lb-1"].checkpoint_type == "Disabled" && hyperv_machine_instance.vm["lb-1"].dvd_drives[0].path == "D:\\ISO\\lb-1-seed.iso"
    error_message = "full: lb has no automatic checkpoints and the seed in the DVD drive"
  }
  assert {
    condition = (
      strcontains(local.seed_files["lb-2"].network_config, "192.0.2.16/24") &&
      strcontains(local.seed_files["lb-2"].network_config, "02:00:00:00:00:06") &&
      strcontains(local.seed_files["lb-2"].user_data, "ssh-ed25519 AAAAtest") &&
      startswith(local.seed_files["lb-2"].user_data, "#cloud-config\n")
    )
    error_message = "full: seed carries address, MAC, key"
  }
}

run "outputs" {
  command = plan

  assert {
    condition     = join(",", output.vm_names) == "talos-cp-1,talos-w-1"
    error_message = "vm_names"
  }
  assert {
    condition     = output.iso_files["talos-cp-1"] != output.iso_files["talos-w-1"]
    error_message = "each Talos node has its own ISO file"
  }
}

run "invalid_mac" {
  command = plan
  variables {
    vms = {
      "talos-cp-1" = { vcpu = 2, ram_gb = 3, disks = [20], mac = "00:15:5D:00:00:01" }
      "talos-w-1"  = { vcpu = 6, ram_gb = 14, disks = [20], mac = "020000000002" }
    }
  }
  expect_failures = [var.vms]
}

run "duplicate_mac" {
  command = plan
  variables {
    vms = {
      "talos-cp-1" = { vcpu = 2, ram_gb = 3, disks = [20], mac = "020000000001" }
      "talos-w-1"  = { vcpu = 6, ram_gb = 14, disks = [20], mac = "020000000001" }
    }
  }
  expect_failures = [var.vms]
}

run "iso_keys_mismatch" {
  command = plan
  variables {
    iso_urls = { "talos-cp-1" = "https://factory.example/image/cp1/metal-amd64.iso" }
  }
  expect_failures = [var.iso_urls]
}

run "iso_keys_overlap" {
  command = plan
  variables {
    cloud_init = {
      ssh_public_key = "ssh-ed25519 AAAAtest test@example"
      gateway        = "192.0.2.1"
      addresses      = { "talos-w-1" = "192.0.2.15" }
    }
  }
  expect_failures = [var.iso_urls, var.debian_image]
}

run "cloud_disk_size_mismatch" {
  command = plan
  variables {
    vms = {
      "talos-cp-1" = { vcpu = 2, ram_gb = 3, disks = [20], mac = "020000000001" }
      "talos-w-1"  = { vcpu = 6, ram_gb = 14, disks = [20, 50], mac = "020000000002" }
      "lb-1"       = { vcpu = 1, ram_gb = 0.5, disks = [8], mac = "020000000005" }
    }
    cloud_init = {
      ssh_public_key = "ssh-ed25519 AAAAtest test@example"
      gateway        = "192.0.2.1"
      addresses      = { "lb-1" = "192.0.2.15" }
    }
  }
  expect_failures = [var.debian_image]
}
