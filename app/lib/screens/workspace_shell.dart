import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../api.dart';
import '../features/auth/logout_flow.dart';
import '../l10n.dart';
import '../live.dart';
import '../models.dart';
import '../notifications.dart';
import '../widgets/workspace/adaptive_navigation.dart';
import 'accounts_screen.dart';
import 'calendar_screen.dart';
import 'emails_screen.dart';
import 'jobs_screen.dart';
import 'onboarding_screen.dart';
import 'settings_screen.dart';

/// Adaptive workspace shell:
/// - Desktop (>= 1040px): extended left sidebar rail + spacious workspace
/// - Tablet (720–1039px): compact left NavigationRail
/// - Mobile (< 720px): bottom NavigationBar with 5 destinations
/// Coordinates shared LiveUpdates, Settings, MailAccounts, tab lifecycle, and Onboarding state.
class WorkspaceShell extends StatefulWidget {
  const WorkspaceShell({
    super.key,
    required this.api,
    required this.login,
    required this.settings,
    required this.onSettingsChanged,
    required this.onLogout,
    required this.onForceLocalLogout,
    required this.onTokenUpdated,
  });

  final ApiClient api;
  final String login;
  final UserSettings settings;
  final void Function(UserSettings settings) onSettingsChanged;
  final Future<String?> Function() onLogout;
  final Future<void> Function() onForceLocalLogout;
  final Future<void> Function(String newToken) onTokenUpdated;

  @override
  State<WorkspaceShell> createState() => _WorkspaceShellState();
}

class _WorkspaceShellState extends State<WorkspaceShell> {
  final _pagesKey = GlobalKey();
  int _tab = 0;
  int _waitingCount = 0;
  int _urgentCount = 0;
  int _draftsCount = 0;
  int _activeJobsCount = 0;
  int _deadJobsCount = 0;
  MailCategory? _requestedCategory;
  int _categoryNonce = 0;
  List<MailAccount> _accounts = const [];
  bool _showOnboarding = false;
  bool _loggingOut = false;

  late final LiveUpdates _live = LiveUpdates(widget.api, login: widget.login);
  Timer? _refreshTimer;
  StreamSubscription<AppEvent>? _liveSub;
  final _notifications = SystemNotifications.instance;

  @override
  void initState() {
    super.initState();
    _liveSub = _live.stream.listen((_) {
      _refreshTimer ??= Timer(const Duration(milliseconds: 300), () {
        _refreshTimer = null;
        _refreshBadges();
      });
    });
    _live.start();
    _bootstrap();
    _notifications.init();
  }

  @override
  void dispose() {
    _refreshTimer?.cancel();
    _liveSub?.cancel();
    _live.dispose();
    super.dispose();
  }

  Future<void> _bootstrap() async {
    _refreshBadges();
    try {
      final list = await widget.api.accounts();
      if (!mounted) return;
      setState(() {
        _accounts = list;
        if (!widget.settings.onboardingCompleted &&
            list.isEmpty &&
            _waitingCount == 0) {
          _showOnboarding = true;
        }
      });
    } on ApiException {
      // AccountsScreen exposes the retry action. Do not infer a new workspace.
    }
  }

  Future<void> _refreshBadges() async {
    try {
      final snap = await widget.api.jobs();
      if (mounted) {
        setState(() {
          _activeJobsCount = snap.activeTotal;
          _deadJobsCount = snap.count('dead');
        });
      }
    } catch (_) {
      // Keep last known counters. JobsScreen displays the API failure.
    }
  }

  Future<void> _confirmLogout() async {
    if (_loggingOut) return;
    _loggingOut = true;
    try {
      final s = S.fromLanguage(widget.settings.language);
      await confirmAndLogout(
        context: context,
        s: s,
        login: widget.login,
        onLogout: widget.onLogout,
        onForceLocalLogout: widget.onForceLocalLogout,
      );
    } finally {
      _loggingOut = false;
    }
  }

  Future<void> _handleLogoutAll() async {
    if (_loggingOut) return;
    final s = S.fromLanguage(widget.settings.language);
    final confirmed = await confirmLogoutAll(context: context, s: s);
    if (!confirmed || !mounted) return;
    _loggingOut = true;
    try {
      await widget.api.logoutAll();
      await widget.onForceLocalLogout();
    } on ApiException catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(e.message)));
    } finally {
      _loggingOut = false;
    }
  }

  void _openOnboarding() => setState(() => _showOnboarding = true);

  void _jumpToMailCategory(MailCategory category) {
    setState(() {
      _requestedCategory = category;
      _categoryNonce++;
      _tab = 0;
    });
  }

  @override
  Widget build(BuildContext context) {
    if (_showOnboarding) {
      return OnboardingScreen(
        api: widget.api,
        login: widget.login,
        initialSettings: widget.settings,
        onSettingsUpdated: widget.onSettingsChanged,
        onCompleted: () {
          setState(() => _showOnboarding = false);
          _bootstrap();
          _refreshBadges();
        },
        onClose: widget.settings.onboardingCompleted
            ? () => setState(() => _showOnboarding = false)
            : null,
      );
    }

    final s = S.fromLanguage(widget.settings.language);

    final pages = [
      EmailsScreen(
        api: widget.api,
        login: widget.login,
        settings: widget.settings,
        accounts: _accounts,
        live: _live,
        isActive: _tab == 0,
        requestedCategory: _requestedCategory,
        categoryNonce: _categoryNonce,
        onWaitingChanged: (n) {
          if (mounted && _waitingCount != n) setState(() => _waitingCount = n);
        },
        onCountsChanged: ({
          required int waiting,
          required int urgent,
          required int drafts,
        }) {
          if (mounted &&
              (_waitingCount != waiting ||
                  _urgentCount != urgent ||
                  _draftsCount != drafts)) {
            setState(() {
              _waitingCount = waiting;
              _urgentCount = urgent;
              _draftsCount = drafts;
            });
          }
        },
        onLogout: widget.onLogout,
        onForceLocalLogout: widget.onForceLocalLogout,
        onOpenCalendar: () => setState(() => _tab = 1),
        onOpenAccounts: () => setState(() => _tab = 2),
        onOpenSettings: () => setState(() => _tab = 4),
      ),
      CalendarScreen(
        api: widget.api,
        settings: widget.settings,
        live: _live,
        isActive: _tab == 1,
        waitingCount: _waitingCount,
        urgentCount: _urgentCount,
        draftsCount: _draftsCount,
        onOpenInbox: () => _jumpToMailCategory(MailCategory.waiting),
        onOpenUrgent: () => _jumpToMailCategory(MailCategory.urgent),
        onOpenDrafts: () => _jumpToMailCategory(MailCategory.drafts),
      ),
      AccountsScreen(
        login: widget.login,
        api: widget.api,
        settings: widget.settings,
        isActive: _tab == 2,
        onAccountsChanged: (list) {
          if (mounted) setState(() => _accounts = list);
        },
      ),
      JobsScreen(
        api: widget.api,
        settings: widget.settings,
        live: _live,
        isActive: _tab == 3,
        onCountsChanged: (active, dead) {
          if (mounted &&
              (_activeJobsCount != active || _deadJobsCount != dead)) {
            setState(() {
              _activeJobsCount = active;
              _deadJobsCount = dead;
            });
          }
        },
      ),
      SettingsScreen(
        api: widget.api,
        login: widget.login,
        settings: widget.settings,
        accounts: _accounts,
        isActive: _tab == 4,
        onSettingsChanged: widget.onSettingsChanged,
        onOpenAccounts: () => setState(() => _tab = 2),
        onOpenOnboarding: _openOnboarding,
        onLogout: _confirmLogout,
        onLogoutAll: _handleLogoutAll,
        onTokenUpdated: widget.onTokenUpdated,
      ),
    ];

    return AdaptiveWorkspaceScaffold(
      selectedIndex: _tab,
      onSelectIndex: (i) => setState(() => _tab = i),
      pages: pages,
      pagesKey: _pagesKey,
      s: s,
      login: widget.login,
      settings: widget.settings,
      waitingCount: _waitingCount,
      activeJobsCount: _activeJobsCount,
      deadJobsCount: _deadJobsCount,
      onLogout: _confirmLogout,
    );
  }
}
