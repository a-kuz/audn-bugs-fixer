//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

static NSString *const appName = @"AUDN Bugs Fixer";
static NSString *const identifier = @"io.github.a-kuz.audn-bugs-fixer";

int isApp(void) {
    @autoreleasepool {
        return [NSBundle.mainBundle.bundleIdentifier isEqualToString:identifier];
    }
}

int reopenDashboard(void) {
    @autoreleasepool {
        for (NSRunningApplication *other in [NSRunningApplication runningApplicationsWithBundleIdentifier:identifier]) {
            if (other.processIdentifier != NSProcessInfo.processInfo.processIdentifier && !other.terminated) {
                [other activateWithOptions:NSApplicationActivateAllWindows];
                [NSWorkspace.sharedWorkspace openURL:other.bundleURL];
                return 1;
            }
        }
        return 0;
    }
}

void dashboardError(const char *text) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        NSAlert *alert = [[NSAlert alloc] init];
        alert.messageText = appName;
        alert.informativeText = [NSString stringWithUTF8String:text];
        [alert runModal];
        [alert release];
    }
}

@interface Dashboard : NSObject <NSApplicationDelegate, WKNavigationDelegate>
@property(nonatomic, retain) NSURL *url;
@property(nonatomic, retain) NSWindow *window;
@property(nonatomic, retain) NSStatusItem *status;
@end

@implementation Dashboard
- (void)showPanel:(id)sender {
    [self.window makeKeyAndOrderFront:nil];
    if (@available(macOS 14.0, *)) [NSApp activate];
    else [NSApp activateIgnoringOtherApps:YES];
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)app hasVisibleWindows:(BOOL)visible {
    [self showPanel:nil];
    return YES;
}

- (void)applicationDidFinishLaunching:(NSNotification *)event {
    NSMenu *bar = [[[NSMenu alloc] init] autorelease];
    NSMenu *app = [[[NSMenu alloc] initWithTitle:appName] autorelease];
    [bar addItemWithTitle:appName action:nil keyEquivalent:@""].submenu = app;
    [app addItemWithTitle:@"Показать панель" action:@selector(showPanel:) keyEquivalent:@"1"].target = self;
    [app addItemWithTitle:@"Закрыть окно" action:@selector(performClose:) keyEquivalent:@"w"];
    [app addItemWithTitle:@"Скрыть" action:@selector(hide:) keyEquivalent:@"h"];
    [app addItem:NSMenuItem.separatorItem];
    [app addItemWithTitle:@"Завершить AUDN Bugs Fixer" action:@selector(terminate:) keyEquivalent:@"q"];
    NSMenu *edit = [[[NSMenu alloc] initWithTitle:@"Правка"] autorelease];
    [bar addItemWithTitle:@"Правка" action:nil keyEquivalent:@""].submenu = edit;
    [edit addItemWithTitle:@"Копировать" action:@selector(copy:) keyEquivalent:@"c"];
    [edit addItemWithTitle:@"Выбрать всё" action:@selector(selectAll:) keyEquivalent:@"a"];
    NSApp.mainMenu = bar;

    self.status = [NSStatusBar.systemStatusBar statusItemWithLength:NSSquareStatusItemLength];
    self.status.button.image = [NSImage imageWithSystemSymbolName:@"waveform.path.ecg" accessibilityDescription:appName];
    self.status.button.toolTip = appName;
    NSMenu *menu = [[[NSMenu alloc] initWithTitle:appName] autorelease];
    [menu addItemWithTitle:@"Открыть панель" action:@selector(showPanel:) keyEquivalent:@""].target = self;
    [menu addItem:NSMenuItem.separatorItem];
    [menu addItemWithTitle:@"Завершить AUDN Bugs Fixer" action:@selector(terminate:) keyEquivalent:@"q"];
    self.status.menu = menu;

    NSRect screen = NSScreen.mainScreen.visibleFrame;
    NSRect frame = NSMakeRect(0,0,MIN(1250,screen.size.width*.93),MIN(865,screen.size.height*.86));
    NSWindowStyleMask style = NSWindowStyleMaskTitled | NSWindowStyleMaskResizable | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable;
    self.window = [[[NSWindow alloc] initWithContentRect:frame styleMask:style backing:NSBackingStoreBuffered defer:NO] autorelease];
    self.window.title = appName;
    self.window.releasedWhenClosed = NO;
    self.window.appearance = [NSAppearance appearanceNamed:NSAppearanceNameDarkAqua];
    self.window.contentMinSize = NSMakeSize(400,420);
    [self.window center];
    [self.window setFrameAutosaveName:@"Dashboard"];
    WKWebViewConfiguration *config = [[[WKWebViewConfiguration alloc] init] autorelease];
    config.websiteDataStore = WKWebsiteDataStore.nonPersistentDataStore;
    WKWebView *web = [[[WKWebView alloc] initWithFrame:frame configuration:config] autorelease];
    web.navigationDelegate = self;
    web.underPageBackgroundColor = [NSColor colorWithSRGBRed:.043 green:.055 blue:.078 alpha:1];
    self.window.contentView = web;
    [web loadRequest:[NSURLRequest requestWithURL:self.url]];
    [self.window makeKeyAndOrderFront:nil];
}

- (void)webView:(WKWebView *)web decidePolicyForNavigationAction:(WKNavigationAction *)action
    decisionHandler:(void (^)(WKNavigationActionPolicy))decision {
    NSURL *url = action.request.URL;
    if ([self.url isEqual:url]) {
        decision(WKNavigationActionPolicyAllow);
        return;
    }
    decision(WKNavigationActionPolicyCancel);
    if ([url isEqual:[NSURL URLWithString:@"NOTICES.txt" relativeToURL:self.url].absoluteURL]) {
        [NSWorkspace.sharedWorkspace openURL:url];
    }
}

- (void)webViewWebContentProcessDidTerminate:(WKWebView *)web {
    [web loadRequest:[NSURLRequest requestWithURL:self.url]];
}
@end

void runDashboard(const char *address) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        Dashboard *delegate = [[Dashboard alloc] init];
        delegate.url = [NSURL URLWithString:[NSString stringWithUTF8String:address]];
        NSApp.delegate = delegate;
        [NSApp run];
        NSApp.delegate = nil;
        [delegate release];
    }
}
