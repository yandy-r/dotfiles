// Disk throughput for the Omarchy bar (port of bin/waybar-disk-activity.sh).
// Reads /proc/diskstats every two seconds; no subprocesses. The bar shows the
// summed read/write of all physical disks; the tooltip lists each one.
// Click opens btop.
import QtQuick
import Quickshell
import Quickshell.Io
import qs.Ui
import qs.Commons
import qs.Commons as Commons

BarWidget {
  id: root
  moduleName: "dotfiles.disk-activity"

  readonly property int sectorBytes: 512
  // Whole disks only: no partitions, loop, ram, zram or device-mapper nodes.
  readonly property var diskName: /^(sd[a-z]+|vd[a-z]+|xvd[a-z]+|hd[a-z]+|nvme\d+n\d+|mmcblk\d+)$/

  property var previous: ({})
  property real lastMs: 0
  property var disks: []
  property real readBps: 0
  property real writeBps: 0

  implicitWidth: button.implicitWidth
  implicitHeight: button.implicitHeight

  Commons.Translations { id: strings; directory: Qt.resolvedUrl("i18n") }

  function barChar(bps) {
    var steps = [[524288000, "█"], [104857600, "▇"], [52428800, "▆"], [10485760, "▅"],
                 [1048576, "▄"], [102400, "▃"], [1024, "▂"]]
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

  function parse(text) {
    var now = Date.now()
    var secs = root.lastMs > 0 ? (now - root.lastMs) / 1000 : 0
    var lines = text.split("\n")
    var next = {}, list = [], totalRead = 0, totalWrite = 0
    for (var i = 0; i < lines.length && i < 1024; i++) {
      var f = lines[i].trim().split(/\s+/)
      // major minor name reads merged sectors_read ms writes merged sectors_written ...
      if (f.length < 10 || !root.diskName.test(f[2])) continue
      var name = f[2], rd = Number(f[5]), wr = Number(f[9])
      if (!isFinite(rd) || !isFinite(wr)) continue
      next[name] = [rd, wr]
      var prev = root.previous[name]
      var rBps = 0, wBps = 0
      if (prev && secs > 0) {
        rBps = Math.max(0, (rd - prev[0]) * root.sectorBytes / secs)
        wBps = Math.max(0, (wr - prev[1]) * root.sectorBytes / secs)
      }
      totalRead += rBps
      totalWrite += wBps
      list.push({ name: name, read: rBps, write: wBps })
    }
    root.previous = next
    root.lastMs = now
    root.disks = list
    root.readBps = totalRead
    root.writeBps = totalWrite
  }

  FileView { id: stats; path: "/proc/diskstats"; printErrors: false; onLoaded: root.parse(text()) }

  Timer {
    interval: 2000
    running: true
    repeat: true
    triggeredOnStart: true
    onTriggered: stats.reload()
  }

  BarIconButton {
    id: button
    anchors.fill: parent
    bar: root.bar
    text: "󰋊"
    labelText: root.vertical || root.disks.length === 0 ? "" : root.barChar(root.readBps) + root.barChar(root.writeBps)
    slotSize: Style.bar.iconSlot * (button.labelText !== "" ? 2 : 1)
    active: root.readBps >= 52428800 || root.writeBps >= 52428800
    tooltipText: {
      if (root.disks.length === 0) return strings.t("tooltip.none")
      var parts = []
      for (var i = 0; i < root.disks.length; i++) {
        var d = root.disks[i]
        parts.push(strings.t("tooltip.disk").arg(d.name).arg(root.human(d.read)).arg(root.human(d.write)))
      }
      return parts.join("\n\n")
    }
    onPressed: function(b) { root.bar.run("omarchy-launch-or-focus-tui btop") }
  }
}
