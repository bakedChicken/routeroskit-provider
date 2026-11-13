# NixOS VM test harness with a MikroTik CHR guest.
#
# CHR is not a NixOS machine, so the test script creates it with the driver's create_machine: QEMU runs
# the image straight from the Nix store (snapshot=on keeps the store copy untouched) with its serial
# console on the driver's console channel and its last port on the test VLAN 1 (ether1 by default). The prelude then
# provisions CHR over the serial console, the way an operator does at first login:
#
#   1. log in as admin with the empty factory password,
#   2. decline the licence text and set the admin password (RouterOS forces this at first login),
#   3. give the test port a static address, enable the www service (plain REST on port 80) and add the test
#      user.
#
# The serial console needs neither an address nor credentials set beforehand, so it works on the
# unmodified factory image. The prelude waits until REST answers for the test user, so the caller's
# testScript starts with a reachable router.
#
# Names available to the caller's testScript:
#   router                                    the CHR QemuMachine (send_console, wait_for_console_text)
#   client                                    NixOS node on VLAN 1 with curl and jq
#   CHR_ADDRESS, CHR_URL                      192.168.1.10 and http://192.168.1.10/rest
#   CHR_PORT                                  the port on the test network, ether<ports>
#   CHR_USER, CHR_PASSWORD                    the full-access test user
#   CHR_ADMIN_PASSWORD                        the admin password set at first login
#   chr_rest(method, path, body=None)         curl from client, returns the parsed JSON reply
{
  pkgs,
  chrImage,
}: {
  name,
  testScript,
  # Extra NixOS module for the client node, e.g. the provider and tofu for later milestones.
  client ? {},
  # Further NixOS nodes on the test network.
  nodes ? {},
  # Ethernet ports of CHR. The test network is on the last one (ether<ports>); the others are
  # unconnected, so a configuration can use ether1 to ether<ports - 1> as its own ports.
  ports ? 1,
}: let
  testPort = "ether${toString ports}";
  # QEMU gives NICs PCI slots in command-line order, and RouterOS numbers ethers in slot order.
  spare = pkgs.lib.concatMapStrings (i: " -netdev user,id=spare${toString i},restrict=on -device virtio-net-pci,netdev=spare${toString i}") (pkgs.lib.range 1 (ports - 1));
in
  pkgs.testers.runNixOSTest {
    inherit name;

    nodes =
      nodes
      // {
        client = {
          imports = [client];
          environment.systemPackages = [pkgs.curl pkgs.jq];
        };
      };

    testScript = ''
      import json
      import shlex
      import time
      from datetime import timedelta

      CHR_ADDRESS = "192.168.1.10"
      CHR_PORT = "${testPort}"
      CHR_URL = f"http://{CHR_ADDRESS}/rest"
      CHR_ADMIN_PASSWORD = "rosform-admin-pw"
      CHR_USER = "rosform"
      CHR_PASSWORD = "rosform-test-pw"

      # TCG, not KVM: under KVM on the nested-virtualisation builder RouterOS stops after "Load system"
      # and never reaches the login prompt. TCG reaches the login prompt in about 15 seconds.
      router = create_machine(
          "${pkgs.qemu_kvm}/bin/qemu-system-x86_64"
          " -machine accel=tcg -m 512"
          " -drive file=${chrImage}/chr.img,format=raw,if=virtio,snapshot=on"
          "${spare}"
          " -netdev vde,id=lan,sock=$QEMU_VDE_SOCKET_1"
          " -device virtio-net-pci,netdev=lan,mac=52:54:00:12:01:0a",
          name="router",
      )
      # Registered with the driver so its cleanup stops the router too.
      driver.machines_qemu.append(router)


      def chr_rest(method, path, body=None):
          """Call the CHR REST API from the client node and return the parsed JSON reply."""
          cmd = [
              "curl", "--silent", "--show-error", "--fail-with-body",
              "--user", f"{CHR_USER}:{CHR_PASSWORD}",
              "--request", method,
              f"{CHR_URL}/{path}",
          ]
          if body is not None:
              cmd += ["--header", "Content-Type: application/json", "--data", json.dumps(body)]
          out = client.succeed(shlex.join(cmd))
          return json.loads(out) if out.strip() else None


      def chr_type(text, expect, timeout=timedelta(seconds=60)):
          """Wait for the prompt to be drawn, type on the CHR serial console, then wait for a console line
          matching expect."""
          time.sleep(2)
          router.send_console(text)
          router.wait_for_console_text(expect, timeout=timeout)


      # Before start_all, which would start the router without allow_reboot: with it, a reboot
      # restarts RouterOS in the same QEMU, which keeps the snapshot overlay.
      router.start(allow_reboot=True)
      start_all()

      # The driver sees complete console lines only, and RouterOS prompts end without a newline. Each
      # step therefore waits for the line before a prompt, pauses until the prompt is drawn, types, and
      # the echo of the typed text completes the prompt line.
      with subtest("CHR first login over the serial console"):
          router.wait_for_console_text(r"MikroTik 7\.25", timeout=timedelta(minutes=5))
          chr_type("admin\r", r"Login: admin")
          chr_type("\r", r"Password:")
          router.wait_for_console_text(r"MikroTik RouterOS 7\.25", timeout=timedelta(minutes=2))
          chr_type("n", r"software license\? \[Y/n\]: n")
          router.wait_for_console_text(r"Change your password", timeout=timedelta(minutes=1))
          chr_type(CHR_ADMIN_PASSWORD + "\r", r"new password> \*")
          chr_type(CHR_ADMIN_PASSWORD + "\r", r"Password changed")
          chr_type(
              f"/ip address add address={CHR_ADDRESS}/24 interface={CHR_PORT};"
              " /ip service set www disabled=no;"
              f" /user add name={CHR_USER} group=full password={CHR_PASSWORD};"
              ' :put ("rosform-" . "ready")\r',
              r"rosform-ready",
          )

      with subtest("CHR REST answers for the test user"):
          client.wait_for_unit("multi-user.target")
          client.wait_until_succeeds(
              f"curl --silent --fail --user {CHR_USER}:{CHR_PASSWORD} {CHR_URL}/system/resource",
              timeout=timedelta(minutes=2),
          )

      ${testScript}
    '';
  }
