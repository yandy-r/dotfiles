// Network throughput for the Omarchy bar (port of bin/waybar-net-activity.sh).
// Reads /proc/net/route and /proc/net/dev every two seconds; no subprocesses.
// Click opens Omarchy's network panel.
import QtQuick
import Quickshell
import Quickshell.Io
import qs.Ui
import qs.Commons
import qs.Commons as Commons

BarWidget {
  id: root
  moduleName: "dotfiles.net-activity"

  property string iface: ""
  property string gateway: ""
  property bool wireless: false
  property real rxBps: 0
  property real txBps: 0
  property real lastRx: -1
  property real lastTx: -1
  property real lastMs: 0

  implicitWidth: button.implicitWidth
  implicitHeight: button.implicitHeight

  Commons.Translations { id: strings; directory: Qt.resolvedUrl("i18n") }

  // Eight-step block bar, thresholds from the waybar script (bytes/s).
  function barChar(bps) {
    var steps = [[104857600, "█"], [52428800, "▇"], [10485760, "▆"], [1048576, "▅"],
                 [102400, "▄"], [10240, "▃"], [1024, "▂"]]
    for (var i = 0; i < steps.length; i++)
      if (bps >= steps[i][0]) return steps[i][1]
    return "▁"
  }

  function human(bps) {
    var units = [[1073741824, "G"], [1048576, "M"], [1024, "K"]]
    for (var i = 0; i < units.length; i++)
      if (bps >= units[i][0]) return Commons.I18n.formatNumber(bps / units[i][0], 1) + units[i][1]
    return Commons.I18n.formatNumber(Math.round(bps), 0) + "B"
  }

  // Little-endian hex IPv4 from /proc/net/route to dotted quad.
  function hexToIp(hex) {
    if (!/^[0-9A-Fa-f]{8}$/.test(hex)) return ""
    var parts = []
    for (var i = 6; i >= 0; i -= 2) parts.push(parseInt(hex.substr(i, 2), 16))
    return parts.join(".")
  }

  function parseRoute(text) {
    var lines = text.split("\n")
    var found = "", gw = ""
    for (var i = 1; i < lines.length && i < 512; i++) {
      var f = lines[i].trim().split(/\s+/)
      // Iface Destination Gateway Flags ... ; default route has destination 0.
      if (f.length > 3 && f[1] === "00000000" && /^[A-Za-z0-9_.:-]{1,32}$/.test(f[0])) {
        found = f[0]
        gw = hexToIp(f[2])
        break
      }
    }
    // Counters belong to one interface: a route change (Wi-Fi to Ethernet,
    // VPN) starts a fresh baseline instead of diffing two interfaces.
    if (found !== root.iface) {
      root.lastRx = -1
      root.rxBps = 0
      root.txBps = 0
    }
    root.iface = found
    root.gateway = gw === "0.0.0.0" ? "" : gw
  }

  function parseWireless(text) {
    root.wireless = root.iface !== "" && text.indexOf(root.iface + ":") !== -1
  }

  function parseDev(text) {
    if (root.iface === "") {
      root.rxBps = 0; root.txBps = 0; root.lastRx = -1
      return
    }
    var lines = text.split("\n")
    for (var i = 2; i < lines.length && i < 512; i++) {
      var line = lines[i]
      var colon = line.indexOf(":")
      if (colon < 0 || line.substring(0, colon).trim() !== root.iface) continue
      var f = line.substring(colon + 1).trim().split(/\s+/)
      var rx = Number(f[0]), tx = Number(f[8])
      if (!isFinite(rx) || !isFinite(tx)) return
      var now = Date.now()
      if (root.lastRx >= 0 && now > root.lastMs) {
        var secs = (now - root.lastMs) / 1000
        root.rxBps = Math.max(0, (rx - root.lastRx) / secs)
        root.txBps = Math.max(0, (tx - root.lastTx) / secs)
      }
      root.lastRx = rx; root.lastTx = tx; root.lastMs = now
      return
    }
  }

  FileView { id: route; path: "/proc/net/route"; printErrors: false; onLoaded: root.parseRoute(text()) }
  FileView { id: wifi; path: "/proc/net/wireless"; printErrors: false; onLoaded: root.parseWireless(text()) }
  FileView { id: dev; path: "/proc/net/dev"; printErrors: false; onLoaded: root.parseDev(text()) }

  Timer {
    interval: 2000
    running: true
    repeat: true
    triggeredOnStart: true
    onTriggered: { route.reload(); wifi.reload(); dev.reload() }
  }

  BarIconButton {
    id: button
    anchors.fill: parent
    bar: root.bar
    text: root.iface === "" ? "󰲛" : (root.wireless ? "󰖩" : "󰈀")
    labelText: root.vertical || root.iface === "" ? "" : root.barChar(root.rxBps) + root.barChar(root.txBps)
    slotSize: Style.bar.iconSlot * (button.labelText !== "" ? 2 : 1)
    active: root.rxBps >= 10485760 || root.txBps >= 10485760
    tooltipText: root.iface === ""
      ? strings.t("tooltip.disconnected")
      : root.iface
        + (root.gateway !== "" ? "\n" + strings.t("tooltip.gateway").arg(root.gateway) : "")
        + "\n" + strings.t("tooltip.rates").arg(root.human(root.rxBps)).arg(root.human(root.txBps))
    onPressed: function(b) { root.bar.run("omarchy-shell shell toggle omarchy.network") }
  }
}
