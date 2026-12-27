import { useEffect } from "react";
import { Route, Switch, useLocation } from "wouter";
import { api, setUnauthorizedHandler } from "./api/client";
import { BottomNav, SearchBar, Toast, TopBar } from "./components/Chrome";
import { FullPlayer, MiniPlayer, PlayerBar } from "./components/player/Players";
import { QueueList } from "./components/player/QueueList";
import { Sidebar } from "./components/Sidebar";
import { Empty, Spinner } from "./components/ui";
import { useIsDesktop } from "./hooks/useMediaQuery";
import { useAudioController } from "./player/useAudioController";
import { useAppStore } from "./stores/app";
import { FolderView } from "./views/FolderView";
import { LoginView, SettingsView } from "./views/SettingsView";
import { ChatView } from "./views/ChatView";
import { SimilarView } from "./views/AiViews";
import { AtlasView } from "./views/AtlasView";
import { WantedView } from "./views/WantedView";
import { useChatConnection } from "./hooks/useChatConnection";
import { trackPlays } from "./player/plays";
import { trackProgress } from "./player/progress";
import { AudiobooksView } from "./views/AudiobooksView";
import { HistoryView } from "./views/HistoryView";
import { GeneratorView } from "./views/GeneratorView";
import { PlaylistView, PlaylistsView } from "./views/PlaylistsView";
import { EntitiesView, EntityView, FavoritesView, GenreView, GenresView, HomeView, LibraryHub, ReleasesView, SearchView } from "./views/views";
import { ActionSheet } from "./components/ActionSheet";
import { CastPicker } from "./components/player/Cast";

function Routes() {
  return (
    <Switch>
      <Route path="/" component={HomeView} />
      <Route path="/f/:id">{(p) => <FolderView key={p.id} id={Number(p.id)} />}</Route>
      <Route path="/releases" component={ReleasesView} />
      <Route path="/artists">{() => <EntitiesView kind="artists" />}</Route>
      <Route path="/artists/:id">{(p) => <EntityView key={p.id} kind="artists" id={Number(p.id)} />}</Route>
      <Route path="/labels">{() => <EntitiesView kind="labels" />}</Route>
      <Route path="/labels/:id">{(p) => <EntityView key={p.id} kind="labels" id={Number(p.id)} />}</Route>
      <Route path="/genres" component={GenresView} />
      <Route path="/genres/:name">{(p) => <GenreView key={p.name} name={decodeURIComponent(p.name)} />}</Route>
      <Route path="/audiobooks" component={AudiobooksView} />
      <Route path="/library" component={LibraryHub} />
      <Route path="/favorites" component={FavoritesView} />
      <Route path="/playlists" component={PlaylistsView} />
      <Route path="/playlists/:id">{(p) => <PlaylistView key={p.id} id={Number(p.id)} />}</Route>
      <Route path="/generator" component={GeneratorView} />
      <Route path="/search" component={SearchView} />
      <Route path="/settings" component={SettingsView} />
      <Route path="/chat" component={ChatView} />
      <Route path="/history" component={HistoryView} />
      <Route path="/ai" component={AtlasView} />
      <Route path="/wanted" component={WantedView} />
      <Route path="/similar/:kind/:id">
        {(p) => (p.kind === "folders" || p.kind === "tracks" ? <SimilarView key={p.kind + p.id} kind={p.kind} id={Number(p.id)} /> : <Empty>not found</Empty>)}
      </Route>
      <Route>
        <Empty>not found</Empty>
      </Route>
    </Switch>
  );
}

function Shell() {
  useAudioController();
  useChatConnection();
  useEffect(() => trackPlays(), []); // listening history
  useEffect(() => trackProgress(), []); // where the user is in an audiobook
  const desktop = useIsDesktop();
  const queueOpen = useAppStore((s) => s.queueOpen);
  const [loc] = useLocation();

  if (desktop) {
    return (
      <div className="flex h-full w-full max-w-[100vw] flex-col overflow-x-hidden">
        <div className="flex min-h-0 min-w-0 flex-1 overflow-x-hidden">
          <Sidebar />
          <main className="flex min-w-0 flex-1 flex-col overflow-x-hidden">
            <TopBar />
            <Routes />
          </main>
          {queueOpen && (
            <aside className="flex w-80 shrink-0 flex-col border-l border-line bg-panel">
              <div className="px-4 pt-3 text-sm font-semibold">queue</div>
              <QueueList className="min-h-0 flex-1" />
            </aside>
          )}
        </div>
        <PlayerBar />
        <FullPlayer />
        <ActionSheet />
        <CastPicker />
        <Toast />
      </div>
    );
  }
  return (
    <div className="flex h-full w-full max-w-[100vw] flex-col overflow-hidden">
      {/* only the views scroll, never the page: the player bar and the bottom nav stay at the bottom */}
      <main className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden pt-safe">
        {loc === "/search" && (
          <div className="shrink-0 px-4 pt-3">
            <SearchBar autoFocus />
          </div>
        )}
        <Routes />
      </main>
      <MiniPlayer />
      <BottomNav />
      <FullPlayer />
      <ActionSheet />
      <CastPicker />
      <Toast />
    </div>
  );
}

export function App() {
  const user = useAppStore((s) => s.user);
  const checked = useAppStore((s) => s.authChecked);
  useEffect(() => {
    setUnauthorizedHandler(() => useAppStore.getState().setUser(null));
    api.me().then(
      (u) => useAppStore.getState().setUser(u),
      () => useAppStore.getState().setUser(null),
    );
  }, []);
  if (!checked) {
    return (
      <div className="flex h-full items-center justify-center">
        <Spinner />
      </div>
    );
  }
  return user ? <Shell /> : <LoginView />;
}
