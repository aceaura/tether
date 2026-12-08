import 'dart:convert';

import 'package:flutter/services.dart';

import '../agent/models.dart';
import 'agent_binary.dart';

/// Bundled copy of `skills/tether/SKILL.md`; `skill_asset_test.dart` keeps the
/// two byte-identical so the copied skill never drifts from the shipped manual.
const skillAssetPath = 'assets/skill/tether.md';

Future<String> loadSkillManual() => rootBundle.loadString(skillAssetPath);

const _fallbackFront = '''
---
name: tether
description: 通过 tether-control CLI 在已配对远端主机上执行命令、截屏与键鼠操作的完整使用规则。
---''';

/// The clipboard payload is a complete skill file named `tether`: the harness
/// saves it as `skills/tether/SKILL.md`, and the session it was generated from
/// is only a snapshot — the user names the target session in the conversation.
///
/// [cliPath] 是**实际解析到的** `tether-control` 绝对路径（Requirement 8.4）；
/// 省略时按 `agent_binary.dart` 的解析顺序现场解析，绝不假设 PATH 里有
/// `tether-control`。文本里只出现本机二进制路径，**不含 relay token**。
String buildSkillText(
  ControllerState s,
  String manual, {
  DateTime? now,
  String? cliPath,
  required String home,
}) {
  final lines = const LineSplitter().convert(manual.replaceAll('\r\n', '\n'));
  var front = _fallbackFront;
  var body = lines;
  if (lines.isNotEmpty && lines.first.trim() == '---') {
    var close = 1;
    while (close < lines.length && lines[close].trim() != '---') {
      close++;
    }
    if (close < lines.length) {
      front = lines.sublist(0, close + 1).join('\n');
      body = lines.sublist(close + 1);
    }
  }

  final target = s.sessionName.isEmpty ? '（未建立会话）' : s.sessionName;
  final host = s.host.isEmpty ? '未知主机' : s.host;
  final osArch = [s.os, s.arch].where((v) => v.isNotEmpty).join('/');
  final mode = s.mode.isEmpty ? '未知' : s.mode;
  final shell = s.shell.isEmpty
      ? '未探测（先跑 tether-control info --shells）'
      : s.shell;
  final sid = s.sid.isEmpty ? '—' : s.sid;
  final stamp = _stamp(now ?? DateTime.now());

  final buf = StringBuffer()
    ..writeln(front)
    ..writeln()
    ..writeln(
      '> 本文件由 Tether Desktop 于 $stamp 生成。**请把它保存为 `skills/tether/SKILL.md`**'
      '（覆盖同名技能），保存后即可按本手册用 `tether-control` 操作远端。',
    )
    ..writeln()
    ..writeln('## 本机 Tether Desktop 当前会话（生成时快照）')
    ..writeln()
    ..writeln('| 项 | 值 |')
    ..writeln('|---|---|')
    ..writeln('| TETHER_HOME | `$home` |')
    ..writeln('| target | `$target` |')
    ..writeln('| sid | `$sid` |')
    ..writeln('| 主机 | $host · $osArch |')
    ..writeln('| 模式 | `$mode` |')
    ..writeln('| shell | `$shell` |')
    ..writeln()
    ..writeln(
      '这段快照只用于辅助 harness 继续使用 Tether Desktop 当前会话。'
      '所有 `tether-control` 调用都必须显式使用上面的 `TETHER_HOME`，不得换 home、另起 daemon 或重新 connect；'
      '只使用 CLI 绝对路径并不能保证连到 Desktop 当前 daemon。',
    )
    ..writeln(
      '靶机以用户在对话里给出的会话名为准（用户会直接粘贴名字，例如「操作 $target」）：'
      '命令一律显式带 `--target <名字>`。',
    )
    ..writeln(
      '未给名字时先 `tether-control ls --json`：池里只有一台才直接用，'
      '多台必须把候选原样给用户选，不得自己挑。',
    )
    ..writeln('上面的快照只用于核对：会话可能已离线，也可能被同名新会话取代。');
  final cli = cliPath ?? resolveCliBinary();
  if (cli != null && cli.isNotEmpty) {
    buf
      ..writeln()
      ..writeln(
        '本机实际解析到的 `tether-control` 绝对路径：`$cli`'
        '（`tether-control-daemon` 与它同目录，daemon 会自动拉起；'
        'PATH 里没有 `tether-control` 时直接用这个绝对路径调用）。',
      );
  }
  buf
    ..writeln()
    ..writeln(body.join('\n').trimLeft());
  return buf.toString();
}

String _stamp(DateTime t) {
  String two(int v) => v.toString().padLeft(2, '0');
  return '${t.year}-${two(t.month)}-${two(t.day)} ${two(t.hour)}:${two(t.minute)}';
}
