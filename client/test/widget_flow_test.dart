import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/process_host.dart';
import 'package:tether_desktop_gui/main.dart';
import 'package:tether_desktop_gui/state/agent_controller.dart';
import 'package:tether_desktop_gui/state/state_mirror.dart';

class FakeHost extends ProcessHost {
  final _lines = StreamController<HostLine>.broadcast();
  final _exits = StreamController<int>.broadcast();
  final List<String> keys = [];

  @override
  Stream<HostLine> get lines => _lines.stream;

  @override
  Stream<int> get exits => _exits.stream;

  @override
  Future<void> spawn(String binary, List<String> args, Map<String, String> env) async {}

  @override
  void writeKey(String key) => keys.add(key);

  @override
  void kill() {}

  void emit(String line) => _lines.add(HostLine(line, false));

  void exitWith(int code) => _exits.add(code);
}

void main() {
  late FakeHost host;
  late AgentController c;
  late Directory home;

  setUp(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async => null);
    home = Directory.systemTemp.createTempSync('tether-widget-test');
    host = FakeHost();
    c = AgentController(
      host: host,
      mirror: StateMirror(home.path),
      resolveBinary: () => 'fake/tether-agent',
    );
    c.state.relay = 'ws://127.0.0.1:8091';
    c.state.policy = 'confirm';
  });

  tearDown(() {
    c.dispose();
    home.deleteSync(recursive: true);
  });

  testWidgets('config -> start -> pair code -> confirm -> allow -> filter -> stop', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    await tester.pumpWidget(TetherApp(controller: c));
    await tester.pump();

    expect(find.byKey(const Key('start-button')), findsOneWidget);
    expect(find.byKey(const Key('relay-input')), findsOneWidget);

    await tester.tap(find.byKey(const Key('start-button')));
    await tester.pump();
    expect(c.state.status, SessionStatus.starting);

    host.emit('  PAIR CODE:  ABCD-1234');
    await tester.pump();
    expect(find.byKey(const Key('pair-code')), findsOneWidget);
    expect(find.text('ABCD-1234'), findsOneWidget);

    await tester.tap(find.byKey(const Key('copy-pair')));
    await tester.pump();
    expect(find.text('已复制'), findsOneWidget);

    host.emit('2026-12-05T10:00:00Z RECV id=abc client=cli shell=bash cwd=/tmp timeout=30s');
    host.emit('  cmd: echo ui-flow');
    host.emit('[tether] client=cli cmd=echo ui-flow');
    await tester.pump();
    expect(find.byKey(const Key('confirm-bar')), findsOneWidget);

    await tester.tap(find.byKey(const Key('allow-button')));
    await tester.pump();
    expect(host.keys, ['y']);
    expect(find.byKey(const Key('confirm-bar')), findsNothing);

    host.emit('2026-12-05T10:00:01Z EXEC screen id=abc level=1 bytes=99 sha=x 100x100 monitor=0 dur=2ms');
    await tester.pump();
    await tester.tap(find.byKey(const Key('chip-cmd')));
    await tester.pump();
    expect(c.filter, 'cmd');
    expect(find.textContaining('capture level=1'), findsNothing);

    await tester.tap(find.byKey(const Key('stop-button')));
    await tester.pump();
    expect(c.state.status, SessionStatus.stopping);

    host.exitWith(0);
    await tester.pump();
    expect(c.state.status, SessionStatus.stopped);
    expect(find.byKey(const Key('config-button')), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });
}
