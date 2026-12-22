import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/process_host.dart';
import 'package:tether_desktop_gui/state/controller_controller.dart';
import 'package:tether_desktop_gui/state/session_manager.dart';

/// 不起任何子进程：spawn 只记录 argv / env。
class FakeHost extends ProcessHost {
  final _lines = StreamController<HostLine>.broadcast();
  final _exits = StreamController<int>.broadcast();
  List<String> args = [];
  Map<String, String> env = {};
  bool killed = false;

  @override
  Stream<HostLine> get lines => _lines.stream;

  @override
  Stream<int> get exits => _exits.stream;

  @override
  int get pid => 4242;

  @override
  Future<void> spawn(
    String binary,
    List<String> args,
    Map<String, String> env,
  ) async {
    this.args = args;
    this.env = env;
  }

  @override
  void kill() => killed = true;

  void emit(String line) => _lines.add(HostLine(line, false));

  void exitWith(int code) => _exits.add(code);
}

class HostFactory {
  final List<FakeHost> hosts = [];
  final List<String> elevatedDirs = [];

  FakeHost call() {
    final h = FakeHost();
    hosts.add(h);
    return h;
  }

  FakeHost elevated(String dir) {
    elevatedDirs.add(dir);
    final h = FakeHost();
    hosts.add(h);
    return h;
  }
}

void main() {
  late Directory home;
  late HostFactory factory;
  late SessionManager manager;

  SessionManager build() => SessionManager(
    home: home.path,
    resolveAgentBinary: () => 'fake/tether-agent',
    // 没有 CLI 就不会起任何进程：控制端路径只验证状态层。
    resolveCliBinary: () => null,
    hostFactory: factory.call,
    elevatedHostFactory: factory.elevated,
    random: Random(7),
  );

  setUp(() {
    home = Directory.systemTemp.createTempSync('tether-session-manager');
    factory = HostFactory();
    manager = build();
  });

  tearDown(() async {
    manager.dispose();
    // 让排队的 persist() 写完，Windows 上否则目录删不掉。
    await Future<void>.delayed(const Duration(milliseconds: 60));
    try {
      if (home.existsSync()) home.deleteSync(recursive: true);
    } catch (_) {
      // 临时目录清理失败不影响断言。
    }
  });

  test(
    'temporary agent session keeps ttl / idle and gets its own home',
    () async {
      final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
      await manager.start(e.id);

      final host = factory.hosts.first;
      expect(
        host.args,
        containsAllInOrder(['-relay', 'ws://127.0.0.1:8091', '-mode', 'shell']),
      );
      expect(host.args, containsAllInOrder(['-ttl', '2h', '-idle', '15m']));
      expect(host.args, containsAllInOrder(['-pair-ttl', '5m']));
      expect(host.args, containsAllInOrder(['-name', 'box']));
      expect(host.args, isNot(contains('-long')));
      expect(host.env['TETHER_HOME'], p.join(home.path, 'agents', e.id));
      expect(Directory(p.join(home.path, 'agents', e.id)).existsSync(), isTrue);
      expect(factory.elevatedDirs, [p.join(home.path, 'elevated', e.id)]);
    },
  );

  test('long agent session passes -long and drops -ttl / -idle', () async {
    final e = manager.createAgent(
      name: 'keeper',
      relay: 'ws://127.0.0.1:8091',
      mode: 'gui',
      long: true,
      ttlText: '2h',
      idleText: '15m',
    );
    await manager.start(e.id);

    final args = factory.hosts.first.args;
    expect(args, contains('-long'));
    expect(args, isNot(contains('-ttl')));
    expect(args, isNot(contains('-idle')));
    expect(args, containsAllInOrder(['-mode', 'gui', '-pair-ttl', '5m']));
  });

  test(
    'two agent sessions stay isolated (home, mirror, elevated dir)',
    () async {
      final a = manager.createAgent(name: 'a', relay: 'ws://127.0.0.1:8091');
      final b = manager.createAgent(
        name: 'b',
        relay: 'ws://127.0.0.1:8091',
        long: true,
      );
      await manager.start(a.id);
      await manager.start(b.id);

      expect(factory.hosts.length, 4); // 每个会话一个普通 host + 一个提权 host
      expect(a.agent!.agentHome, isNot(b.agent!.agentHome));
      expect(factory.elevatedDirs, [
        p.join(home.path, 'elevated', a.id),
        p.join(home.path, 'elevated', b.id),
      ]);
      expect(
        File(p.join(home.path, 'ui-${a.id}-state.json')).existsSync(),
        isTrue,
      );
      expect(
        File(p.join(home.path, 'ui-${b.id}-state.json')).existsSync(),
        isTrue,
      );
      // 兼容镜像仍写「最近一次会话」。
      expect(File(p.join(home.path, 'ui-state.json')).existsSync(), isTrue);
      expect(
        File(p.join(home.path, 'ui-${a.id}-comm.log')).existsSync(),
        isTrue,
      );

      await manager.stop(a.id);
      expect(a.agent!.state.status, SessionStatus.stopping);
      expect(b.live, isTrue);
    },
  );

  test('sessions.json is written atomically and carries every field', () async {
    final e = manager.createAgent(
      name: 'box',
      relay: 'ws://127.0.0.1:8091',
      mode: 'gui',
      privilege: 'admin',
      long: true,
      ttlText: '90m',
      idleText: '10m',
      pairTtlText: '12m',
    );
    final c = manager.createController(
      name: 'prod-db',
      code: 'ABCD-1234',
      relay: 'ws://127.0.0.1:8091',
      connectTimeoutText: '2m',
    );
    await manager.persist();

    final f = File(p.join(home.path, 'sessions.json'));
    expect(f.existsSync(), isTrue);
    expect(File('${f.path}.tmp').existsSync(), isFalse);
    final raw = jsonDecode(f.readAsStringSync()) as Map<String, dynamic>;
    expect(raw['version'], 1);
    final list = (raw['sessions'] as List).cast<Map<String, dynamic>>();
    expect(list.length, 2);
    final agent = list.firstWhere((m) => m['role'] == 'agent');
    expect(agent['id'], e.id);
    expect(agent['name'], 'box');
    expect(agent['relay'], 'ws://127.0.0.1:8091');
    expect(agent['mode'], 'gui');
    expect(agent['privilege'], 'admin');
    expect(agent['long'], isTrue);
    expect(agent['ttlText'], '90m');
    expect(agent['idleText'], '10m');
    expect(agent['pairTtlText'], '12m');
    expect(agent['createdAt'], isA<String>());
    expect(agent['lastStatus'], isA<String>());
    final ctl = list.firstWhere((m) => m['role'] == 'controller');
    expect(ctl['id'], c.id);
    expect(ctl['connectTimeoutText'], '2m');
    expect(ctl.containsKey('long'), isFalse);
    expect(c.effectiveLong, isNull);
  });

  test('legacy controller mode choices are ignored on restore', () {
    final e = SessionEntry.fromJson({
      'id': 'legacy-controller',
      'role': 'controller',
      'long': true,
      'lastStatus': 'stopped',
    });

    expect(e.long, isFalse);
    expect(e.effectiveLong, isNull);
    expect(e.toJson().containsKey('long'), isFalse);
  });

  test('restore keeps ids, restarts only long agent sessions', () async {
    final temp = manager.createAgent(
      name: 'temp',
      relay: 'ws://127.0.0.1:8091',
    );
    final long = manager.createAgent(
      name: 'long',
      relay: 'ws://127.0.0.1:8091',
      long: true,
    );
    final ctl = manager.createController(name: 'prod', code: 'ABCD-1234');
    await manager.persist();
    manager.dispose();

    factory = HostFactory();
    manager = build();
    await manager.restore();

    expect(manager.sessions.map((e) => e.id).toList(), [
      temp.id,
      long.id,
      ctl.id,
    ]);
    expect(manager.byId(long.id)!.long, isTrue);
    // 长期被控端会话自动重新启动并保留原模式。
    final spawned = factory.hosts.where((h) => h.args.isNotEmpty).toList();
    expect(spawned.length, 1);
    expect(spawned.single.args, contains('-long'));
    // 临时会话与控制端会话保持已停止、不自动连接。
    expect(manager.byId(temp.id)!.status, SessionStatus.stopped);
    expect(manager.byId(temp.id)!.live, isFalse);
    expect(manager.byId(ctl.id)!.status, SessionStatus.stopped);
    expect(manager.byId(ctl.id)!.live, isFalse);
    expect(manager.liveCount, 1);
    expect(manager.anyLive, isTrue);
  });

  test('restore tolerates a missing or broken manifest', () async {
    await manager.restore();
    expect(manager.sessions, isEmpty);

    File(p.join(home.path, 'sessions.json')).writeAsStringSync('{ not json');
    await manager.restore();
    expect(manager.sessions, isEmpty);
  });

  test(
    'stop on a restored session lands on stopped without a child process',
    () async {
      final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
      await manager.persist();
      manager.dispose();

      factory = HostFactory();
      manager = build();
      await manager.restore(autoStartLong: false);
      expect(manager.byId(e.id)!.status, SessionStatus.stopped);

      await manager.stop(e.id);
      expect(manager.byId(e.id)!.status, SessionStatus.stopped);
    },
  );

  test('remove drops the entry from the list and the manifest', () async {
    final a = manager.createAgent(name: 'a', relay: 'ws://127.0.0.1:8091');
    final b = manager.createAgent(name: 'b', relay: 'ws://127.0.0.1:8091');
    await manager.remove(a.id);

    expect(manager.sessions.map((e) => e.id), [b.id]);
    final raw = jsonDecode(
      File(p.join(home.path, 'sessions.json')).readAsStringSync(),
    );
    expect(((raw as Map)['sessions'] as List).length, 1);
    expect(manager.byId(a.id), isNull);
  });

  test('controller remove hides the entry before background cleanup', () async {
    final c = manager.createController(name: 'prod', code: 'ABCD-1234');
    c.controller!.state.sid = 'abcdef1234';
    c.controller!.state.status = SessionStatus.paired;

    final pending = manager.remove(c.id);

    expect(manager.byId(c.id), isNull);
    expect(manager.sessions, isEmpty);
    expect(c.controller, isNotNull);
    await pending;
    expect(c.controller, isNull);
  });

  test('controller audit path is derived from the sid', () {
    final c = manager.createController(name: 'prod', code: 'ABCD-1234');
    expect(p.basename(c.controller!.auditPath), 'client-audit.log');

    c.controller!.state.sid = 'abcdef1234';
    expect(p.basename(c.controller!.auditPath), 'client-audit-abcdef12.log');
    expect(c.controller!.sidShort, 'abcdef12');
    expect(ControllerController.sid8('abc'), 'abc');
  });

  test(
    'restored controller carries its sid into the automatic attach path',
    () async {
      final c = manager.createController(
        name: 'prod',
        code: 'ABCD-1234',
        sid: 'deadbeef',
      );
      expect(c.controller!.state.sid, 'deadbeef');
      await manager.persist();
      manager.dispose();

      factory = HostFactory();
      manager = build();
      await manager.restore(autoStartLong: false);

      expect(manager.byId(c.id)!.controller!.state.sid, 'deadbeef');
    },
  );

  test('invalid parameters never create a session', () {
    expect(
      () => manager.createAgent(relay: 'http://nope'),
      throwsA(isA<ArgumentError>()),
    );
    expect(
      () => manager.createAgent(relay: 'ws://x', mode: 'weird'),
      throwsArgumentError,
    );
    expect(
      () => manager.createAgent(relay: 'ws://x', ttlText: 'soon'),
      throwsArgumentError,
    );
    expect(() => manager.createController(code: '  '), throwsArgumentError);
    expect(manager.sessions, isEmpty);
  });

  test('long mode ignores ttl / idle validation', () {
    final e = manager.createAgent(
      relay: 'ws://127.0.0.1:8091',
      long: true,
      ttlText: 'nonsense',
      idleText: '',
    );
    expect(e.long, isTrue);
    expect(
      SessionManager.validateAgent(relay: 'ws://x', ttlText: 'nonsense'),
      isNotNull,
    );
  });

  test('worst status ranks error above paired', () async {
    final a = manager.createAgent(name: 'a', relay: 'ws://127.0.0.1:8091');
    final b = manager.createAgent(name: 'b', relay: 'ws://127.0.0.1:8091');
    await manager.start(a.id);
    await manager.start(b.id);
    expect(manager.worstStatus, SessionStatus.starting);

    factory.hosts.first.emit('[paired] session 9f3a2b established');
    factory.hosts[2].emit('[paired] session 9f3a2c established'); // b 的普通 host
    await Future<void>.delayed(Duration.zero);
    expect(a.status, SessionStatus.paired);
    expect(b.status, SessionStatus.paired);
    expect(manager.worstStatus, SessionStatus.paired);

    factory.hosts[2].exitWith(3); // b 的普通 host（hosts[0..1] 属于 a）
    await Future<void>.delayed(Duration.zero);
    expect(b.status, SessionStatus.error);
    expect(manager.worstStatus, SessionStatus.error);
  });

  test('last created entries feed the create-page defaults', () {
    expect(manager.lastAgent, isNull);
    final a = manager.createAgent(name: 'a', relay: 'ws://127.0.0.1:8091');
    final c = manager.createController(name: 'prod', code: 'ABCD-1234');
    expect(manager.lastAgent!.id, a.id);
    expect(manager.lastController!.id, c.id);
  });
}
