import '../agent/models.dart';
import 'agent_binary.dart';

/// Clipboard payload for the CONTEXT card: the session facts plus a ready-to-send
/// instruction, so pasting it into a harness is enough to start operating the
/// session. The relay token is deliberately left out — the local daemon already
/// holds the session and the token is a credential.
///
/// [cliPath] 是**实际解析到的** `tether-control` 绝对路径（Requirement 8.4）；
/// 省略时按 `agent_binary.dart` 的解析顺序现场解析，绝不假设 PATH 里有
/// `tether-control`。本文件只输出会话事实与本机二进制路径，**绝不输出 relay
/// token / relay URL 中的敏感部分**。
String buildContextText(
  ControllerState s, {
  String? cliPath,
  required String home,
}) {
  final target = s.sessionName.isEmpty ? '' : s.sessionName;
  final sid = s.sid.isEmpty ? '—' : s.sid;
  final host = s.host.isEmpty ? '未知主机' : s.host;
  final osArch = [s.os, s.arch].where((v) => v.isNotEmpty).join('/');
  final mode = s.mode.isEmpty ? '未知' : s.mode;
  final shell = s.shell.isEmpty
      ? '未探测（先跑 tether-control info --shells）'
      : s.shell;

  if (target.isEmpty) {
    return '当前没有已配对的远端会话：请先在 Tether Desktop 里连接远端，再复制本段上下文。';
  }

  final buf = StringBuffer()
    ..writeln(
      '这段 CONTEXT 只用于辅助 harness 接管 Tether Desktop 当前已配对会话。'
      '必须继续使用 Desktop 当前的本机 daemon 与会话，**不要重新 connect、不要换 TETHER_HOME、不要另起 daemon**：',
    )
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
      '以下所有 `tether-control` 调用都必须显式使用上面同一个 `TETHER_HOME`；'
      '只使用 CLI 绝对路径并不能保证连到 Desktop 当前 daemon。开始前先确认当前会话在线：',
    )
    ..writeln()
    ..writeln('```bash')
    ..writeln('tether-control ls --json')
    ..writeln('```')
    ..writeln()
    ..writeln(
      '确认返回中存在 sid 完全等于 `$sid` 的会话、状态为 ONLINE 且 `invalid != true` 之后，'
      '每条命令都显式带 `--target $target`，不要依赖"池里只有一台"或同名会话的推断。',
    );
  if (mode == 'gui') {
    buf.writeln(
      '本会话 `mode=gui`：`screen` 与 `input` 可用，`input` 必须带 '
      '`--purpose "<一句话目的>"`。',
    );
  } else {
    buf.writeln(
      '本会话 `mode=$mode`：**不要发 `input` / `screen`**（caps 预检即拒 exit 7），一切操作走 `exec`。',
    );
  }
  final cli = cliPath ?? resolveCliBinary();
  if (cli != null && cli.isNotEmpty) {
    buf
      ..writeln()
      ..writeln(
        '如果 `tether-control` 不在 PATH，用这个可执行文件（实际解析到的绝对路径）：`$cli`。'
        '它只是 Desktop 当前 daemon 的调用入口；不得靠更换 home 或 CLI 路径寻找其它会话。',
      );
  }
  buf
    ..writeln()
    ..writeln(
      'daemon 不可达或池里没有这个 sid（exit 3）时**不要自行 connect 或另起会话**：告诉我，我在 Tether Desktop 里处理。',
    )
    ..writeln(
      'exit 8 先看结果标记：带 `[note] command timed out…` 是**命令超时**（进程树已杀，'
      '不是离线）——缩短命令或加大 `--timeout` 重跑即可；`[stderr]` 里的 `[tether] exec error` 同理。'
      '两者都没有的 exit 8 才是会话离线/票据失效，这时也**不要自行 connect**，'
      '告诉我，我在 Tether Desktop 里重新连接。',
    );
  return buf.toString();
}
