enum LogTag { relay, pair, caps, cmd, result, screen, input, warn, err, agent }

class LogEvent {
  LogEvent(this.ts, this.tag, this.msg,
      {this.bytesOut = 0, this.bytesIn = 0, this.purpose, this.thumbPath});
  final DateTime ts;
  final LogTag tag;
  final String msg;
  final int bytesOut;
  final int bytesIn;

  /// 这次键鼠操控要做什么（人类可读），不是指令本身。
  final String? purpose;

  /// 截屏缩略图的绝对路径；为空表示这次截屏没有留下图。
  final String? thumbPath;
}

enum SessionStatus { config, starting, pairing, retrying, paired, stopping, stopped, error }

sealed class Signal {}

class PairCodeSignal extends Signal {
  PairCodeSignal(this.code);
  final String code;
}

class PairedSignal extends Signal {
  PairedSignal(this.sid);
  final String sid;
}

class RetrySignal extends Signal {
  RetrySignal(this.reason);
  final String reason;
}

class StartSignal extends Signal {
  StartSignal({required this.ttl, required this.agentVersion, required this.mode, required this.policy});
  final Duration ttl;
  final String agentVersion;
  final String mode;
  final String policy;
}

class ModeSignal extends Signal {
  ModeSignal(this.mode);
  final String mode;
}

class PairTtlSignal extends Signal {
  PairTtlSignal(this.ttl);
  final Duration ttl;
}

class ControllerStartSignal extends Signal {
  ControllerStartSignal({
    required this.name,
    required this.host,
    required this.policy,
    required this.mode,
    required this.os,
    required this.arch,
    required this.shell,
  });
  final String name;
  final String host;
  final String policy;
  final String mode;
  final String os;
  final String arch;
  final String shell;
}

class ConfirmSignal extends Signal {
  ConfirmSignal(this.client, this.cmd);
  final String client;
  final String cmd;
}

class ByeSignal extends Signal {}

class ConfirmRequest {
  ConfirmRequest(this.client, this.cmd, this.deadline);
  final String client;
  final String cmd;
  final DateTime deadline;
}

class SessionState {
  SessionStatus status = SessionStatus.config;
  String relay = '';
  String mode = 'shell';
  String policy = 'confirm';
  String ttlText = '2h';
  String idleText = '15m';
  String pairTtlText = '5m';
  Duration pairTtl = const Duration(minutes: 5);
  DateTime? pairIssuedAt;
  String name = '';
  String pairCode = '';
  DateTime? pairExpiresAt;
  String sid = '';
  DateTime? startedAt;
  Duration ttl = Duration.zero;
  Duration idle = const Duration(minutes: 15);
  DateTime? lastEventAt;
  int outBytes = 0;
  int inBytes = 0;
  int agentPid = 0;
  String agentVersion = '';
  String errorText = '';
  bool relayPreset = false;

  /// 这次会话的进程是否以管理员/root 身份运行。
  bool elevated = false;
}

/// 启动时二选一的角色：代理端（被控主机）或操控端（发起配对）。
enum ClientRole { agent, controller }

/// 操控端会话状态：配对后的远端信息来自 `tether-control ls --json`。
class ControllerState {
  SessionStatus status = SessionStatus.config;
  String relay = '';
  String code = '';
  String name = '';
  String sessionName = '';
  String sid = '';
  String host = '';
  String os = '';
  String arch = '';
  String policy = '';
  String mode = '';
  String shell = '';
  String remoteState = '';
  int ttlLeftSec = 0;
  String errorText = '';
  bool relayPreset = false;
  DateTime? connectedAt;
}