import 'package:flutter/foundation.dart';

import '../agent/models.dart';

/// Shared log surface for both roles: the log view renders whatever a role
/// exposes, so the agent and the controller read identically.
abstract class LogSource implements Listenable {
  List<LogEvent> get filteredLogs;
  String get filter;
  void setFilter(String f);
}
