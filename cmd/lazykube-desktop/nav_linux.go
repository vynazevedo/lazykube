//go:build linux && cgo && gtk3

package main

/*
#cgo pkg-config: gtk+-3.0 webkit2gtk-4.1
#include <gtk/gtk.h>
#include <webkit2/webkit2.h>
#include <stdlib.h>
#include <string.h>

extern int lazykubeAllowedURI(char *uri);
extern int lazykubeAllowNativeMessage(char *msg);
extern void lazykubeDocumentCommitted(void);

static gulong lazykube_wails_handler = 0;
static gboolean lazykube_forwarding = FALSE;

static void lazykube_message(WebKitUserContentManager *ucm, WebKitJavascriptResult *result, gpointer data) {
	if (lazykube_forwarding) {
		return;
	}
	char *msg = jsc_value_to_string(webkit_javascript_result_get_js_value(result));
	int allowed = msg != NULL && lazykubeAllowNativeMessage(msg);
	g_free(msg);
	if (!allowed) {
		return;
	}
	lazykube_forwarding = TRUE;
	g_signal_handler_unblock(ucm, lazykube_wails_handler);
	g_signal_emit_by_name(ucm, "script-message-received::external", result);
	g_signal_handler_block(ucm, lazykube_wails_handler);
	lazykube_forwarding = FALSE;
}

static void lazykube_load_changed(WebKitWebView *view, WebKitLoadEvent event, gpointer data) {
	if (event == WEBKIT_LOAD_COMMITTED) {
		lazykubeDocumentCommitted();
	}
}

static int lazykube_gate_messages(WebKitWebView *view) {
	WebKitUserContentManager *ucm = webkit_web_view_get_user_content_manager(view);
	guint sig = g_signal_lookup("script-message-received", WEBKIT_TYPE_USER_CONTENT_MANAGER);
	GQuark detail = g_quark_from_string("external");
	gulong handler = g_signal_handler_find(ucm, G_SIGNAL_MATCH_ID | G_SIGNAL_MATCH_DETAIL, sig, detail, NULL, NULL, NULL);
	if (sig == 0 || handler == 0) {
		return 0;
	}
	if (g_signal_handlers_block_matched(ucm, G_SIGNAL_MATCH_ID | G_SIGNAL_MATCH_DETAIL, sig, detail, NULL, NULL, NULL) != 1) {
		g_signal_handlers_unblock_matched(ucm, G_SIGNAL_MATCH_ID | G_SIGNAL_MATCH_DETAIL, sig, detail, NULL, NULL, NULL);
		return 0;
	}
	lazykube_wails_handler = handler;
	g_signal_connect(ucm, "script-message-received::external", G_CALLBACK(lazykube_message), NULL);
	g_signal_connect(view, "load-changed", G_CALLBACK(lazykube_load_changed), NULL);
	return 1;
}

static gboolean lazykube_decide_policy(WebKitWebView *view, WebKitPolicyDecision *decision, WebKitPolicyDecisionType type, gpointer data) {
	if (type == WEBKIT_POLICY_DECISION_TYPE_NEW_WINDOW_ACTION) {
		webkit_policy_decision_ignore(decision);
		return TRUE;
	}
	if (type == WEBKIT_POLICY_DECISION_TYPE_RESPONSE) {
		WebKitResponsePolicyDecision *response = WEBKIT_RESPONSE_POLICY_DECISION(decision);
		if (!webkit_response_policy_decision_is_mime_type_supported(response)) {
			webkit_policy_decision_ignore(decision);
			return TRUE;
		}
		return FALSE;
	}
	WebKitNavigationAction *action = webkit_navigation_policy_decision_get_navigation_action(WEBKIT_NAVIGATION_POLICY_DECISION(decision));
	WebKitURIRequest *request = webkit_navigation_action_get_request(action);
	const char *uri = webkit_uri_request_get_uri(request);
	if (uri == NULL || !lazykubeAllowedURI((char *)uri)) {
		webkit_policy_decision_ignore(decision);
		return TRUE;
	}
	return FALSE;
}

static GtkWidget *lazykube_create(WebKitWebView *view, WebKitNavigationAction *action, gpointer data) {
	return NULL;
}

static void lazykube_download(WebKitWebContext *context, WebKitDownload *download, gpointer data) {
	webkit_download_cancel(download);
}

static gboolean lazykube_context_menu(WebKitWebView *view, WebKitContextMenu *menu, GdkEvent *event, WebKitHitTestResult *hit, gpointer data) {
	return TRUE;
}

static WebKitWebView *lazykube_find_view(GtkWidget *widget) {
	if (widget == NULL) {
		return NULL;
	}
	if (WEBKIT_IS_WEB_VIEW(widget)) {
		return WEBKIT_WEB_VIEW(widget);
	}
	if (!GTK_IS_CONTAINER(widget)) {
		return NULL;
	}
	GList *children = gtk_container_get_children(GTK_CONTAINER(widget));
	WebKitWebView *found = NULL;
	for (GList *l = children; l != NULL && found == NULL; l = l->next) {
		found = lazykube_find_view(GTK_WIDGET(l->data));
	}
	g_list_free(children);
	return found;
}

static int lazykube_guard(void *window, const char *frameGuard) {
	WebKitWebView *view = lazykube_find_view(GTK_WIDGET(window));
	if (view == NULL) {
		return 0;
	}
	if (!lazykube_gate_messages(view)) {
		return -1;
	}
	WebKitUserScript *script = webkit_user_script_new_for_world(frameGuard, WEBKIT_USER_CONTENT_INJECT_ALL_FRAMES, WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START, "lazykube-guard", NULL, NULL);
	webkit_user_content_manager_add_script(webkit_web_view_get_user_content_manager(view), script);
	webkit_user_script_unref(script);
	g_signal_connect(view, "decide-policy", G_CALLBACK(lazykube_decide_policy), NULL);
	g_signal_connect(view, "create", G_CALLBACK(lazykube_create), NULL);
	g_signal_connect(view, "context-menu", G_CALLBACK(lazykube_context_menu), NULL);
	g_signal_connect(webkit_web_view_get_context(view), "download-started", G_CALLBACK(lazykube_download), NULL);
	WebKitSettings *settings = webkit_web_view_get_settings(view);
	webkit_settings_set_javascript_can_open_windows_automatically(settings, FALSE);
	webkit_settings_set_javascript_can_access_clipboard(settings, FALSE);
	webkit_settings_set_enable_developer_extras(settings, FALSE);
	webkit_settings_set_allow_file_access_from_file_urls(settings, FALSE);
	webkit_settings_set_allow_universal_access_from_file_urls(settings, FALSE);
	webkit_settings_set_allow_modal_dialogs(settings, FALSE);
	webkit_settings_set_enable_write_console_messages_to_stdout(settings, FALSE);
	webkit_settings_set_enable_webaudio(settings, FALSE);
	webkit_settings_set_enable_webgl(settings, FALSE);
	webkit_settings_set_enable_media(settings, FALSE);
	webkit_settings_set_enable_back_forward_navigation_gestures(settings, FALSE);
	return 1;
}
*/
import "C"

import (
	_ "embed"
	"sync/atomic"
	"unsafe"
)

//go:embed frame_guard.js
var frameGuardJS string

var blockedNavigation atomic.Pointer[func(string)]

//export lazykubeAllowNativeMessage
func lazykubeAllowNativeMessage(msg *C.char) C.int {
	if nativeMessages.allow(C.GoString(msg)) {
		return 1
	}
	return 0
}

//export lazykubeDocumentCommitted
func lazykubeDocumentCommitted() {
	nativeMessages.documentCommitted()
}

//export lazykubeAllowedURI
func lazykubeAllowedURI(uri *C.char) C.int {
	raw := C.GoString(uri)
	if allowedURI(raw) {
		return 1
	}
	if f := blockedNavigation.Load(); f != nil {
		(*f)(raw)
	}
	return 0
}

func installNavigationGuard(window unsafe.Pointer) error {
	if window == nil {
		return errGuardPending
	}
	script := C.CString(frameGuardJS)
	defer C.free(unsafe.Pointer(script))
	switch C.lazykube_guard(window, script) {
	case 0:
		return errGuardPending
	case -1:
		return errMessageGate
	}
	return nil
}

func platformSupported() error {
	return nil
}
