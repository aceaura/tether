enum LogTag { relay, pair, caps, cmd, result, screen, input, warn, err, agent }

class LogEvent {
  LogEvent(this.ts, this.tag, this.msg,
      {this.bytesOut = 0,
      this.bytesIn = 0,
      this.purpose,
      this.thumbPath,
      this.inputDetail,
      this.cmdText,
      this.body});
  final DateTime ts;
  final LogTag tag;
  final String msg;
  final int bytesOut;
  final int bytesIn;

  /// 这次键鼠操控要做什么（人类可读），不是指令本身。
  final String? purpose;

  /// 这次键鼠具体按了什么键、鼠标点在哪里（由审计汇总行渲染而来）。
  final String? inputDetail;

  /// 这条 result 回答的是哪条命令（按 id 从前面的 cmd 行配对而来）。
  final String? cmdText;

  /// result 的回复正文（stdout/stderr），已按日志上限截断。
  final String? body;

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
  StartSignal({required this.ttl, required this.agentVersion, required this.mode});
  final Duration ttl;
  final String agentVersion;
  final String mode;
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
    required this.mode,
    required this.os,
    required this.arch,
    required this.shell,
  });
  final String name;
  final String host;
  final String mode;
  final String os;
  final String arch;
  final String shell;
}

/// relay 限流 / 认证窗口：这条会话先退避到窗口之后再试，不无限快速重试
/// （Requirement 1.8）。
class CooldownSignal extends Signal {
  CooldownSignal(this.reason, this.wait);
  final String reason;
  final Duration wait;
}

class ByeSignal extends Signal {}

class SessionState {
  SessionStatus status = SessionStatus.config;
  String relay = '';
  String mode = 'shell';

  /// 这次会话要用哪个身份启动：user（当前用户）或 admin（管理员）。
  String privilege = 'user';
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

  /// relay 限流退避：冷却到什么时候、为什么；null 表示当前没有冷却
  /// （Requirement 1.8 的冷却提示）。
  DateTime? cooldownUntil;
  String cooldownReason = '';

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
  String mode = '';
  String shell = '';
  String remoteState = '';
  int ttlLeftSec = 0;
  String errorText = '';
  bool relayPreset = false;
  DateTime? connectedAt;

  /// relay 限流退避：冷却到什么时候、为什么；null 表示当前没有冷却
  /// （Requirement 1.8 的冷却提示）。
  DateTime? cooldownUntil;
  String cooldownReason = '';
}