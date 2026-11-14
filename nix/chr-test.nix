{
  pkgs,
  chrImage,
}: {
  name,
  testScript,
  client ? {},
  nodes ? {},
  ports ? 1,
}: let
  testPort = "ether${toString ports}";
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

      router = create_machine(
          "${pkgs.qemu_kvm}/bin/qemu-system-x86_64"
          " -machine accel=tcg -m 512"
          " -drive file=${chrImage}/chr.img,format=raw,if=virtio,snapshot=on"
          "${spare}"
          " -netdev vde,id=lan,sock=$QEMU_VDE_SOCKET_1"
          " -device virtio-net-pci,netdev=lan,mac=52:54:00:12:01:0a",
          name="router",
      )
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


      router.start(allow_reboot=True)
      start_all()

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
