//go:build linux && cgo && gtk3

package main

/*
#cgo pkg-config: gtk+-3.0 webkit2gtk-4.1
#include <gtk/gtk.h>
#include <webkit2/webkit2.h>
#include <stdlib.h>
#include <string.h>

extern int lazykubeAllowedURI(char *uri);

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
	if C.lazykube_guard(window, script) == 0 {
		return errGuardPending
	}
	return nil
}

func platformSupported() error {
	return nil
}
