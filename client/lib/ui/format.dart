import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../theme.dart';

String two(int v) => v.toString().padLeft(2, '0');

String fmtDur(Duration d) {
  final s = d.inSeconds < 0 ? 0 : d.inSeconds;
  final h = s ~/ 3600;
  final m = (s % 3600) ~/ 60;
  final sec = s % 60;
  return h > 0 ? '$h:${two(m)}:${two(sec)}' : '${two(m)}:${two(sec)}';
}

String fmtBytes(int b) {
  if (b < 1024) return '$b B';
  if (b < 1024 * 1024) return '${(b / 1024).toStringAsFixed(1)} KiB';
  return '${(b / 1048576).toStringAsFixed(2)} MiB';
}

String fmtClock(DateTime t) =>
    '${t.hour.toString().padLeft(2, '0')}:${t.minute.toString().padLeft(2, '0')}:${t.second.toString().padLeft(2, '0')}';

Color tagColor(LogTag t) => switch (t) {
      LogTag.relay => C.blue,
      LogTag.pair => C.magenta,
      LogTag.caps => C.dim,
      LogTag.cmd => C.cyan,
      LogTag.result => C.green,
      LogTag.screen => C.amber,
      LogTag.input => C.blue,
      LogTag.warn => C.amber,
      LogTag.err => C.red,
      LogTag.agent => C.dim,
    };

/// V1 日志 tag 底色：与 tagColor 同族的深底，不再用透明度叠色。
Color tagBg(LogTag t) => switch (t) {
      LogTag.relay || LogTag.input => C.blueBg,
      LogTag.pair => C.magentaBg,
      LogTag.cmd => C.cyanBg,
      LogTag.screen || LogTag.warn => C.amberBg,
      LogTag.err => C.redBg,
      LogTag.result => C.tagBg,
      LogTag.caps || LogTag.agent => C.tagBg,
    };

Color statusColor(SessionStatus s) => switch (s) {
      SessionStatus.paired => C.green,
      SessionStatus.starting || SessionStatus.pairing => C.cyan,
      SessionStatus.retrying => C.amber,
      SessionStatus.error => C.red,
      _ => C.faint,
    };
