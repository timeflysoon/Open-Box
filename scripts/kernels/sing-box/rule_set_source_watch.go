package rule

import (
	"context"
	"path/filepath"
	"sync"

	"time"

	"github.com/fsnotify/fsnotify"
)

type sourceWatcherKey struct{}

type watchedRuleSetTarget struct {
	reloadPath string
	cleanPath  string
	realPath   string
}

// WithSourceRuleSetWatcher attaches one shared parent-directory fsnotify instance
// for all local rule-set files in a Router lifecycle across all platforms.
// Low-memory builds (iOS) still skip compiled .srs files in NewLocalRuleSet,
// while router/desktop builds share one fsnotify instance across all .srs and
// .json rule-set files instead of allocating an inotify fd per rule-set.
func WithSourceRuleSetWatcher(ctx context.Context) context.Context {
	return context.WithValue(ctx, sourceWatcherKey{}, &sourceRuleSetWatcher{
		sets:   make(map[*LocalRuleSet]watchedRuleSetTarget),
		byPath: make(map[string]map[*LocalRuleSet]struct{}),
	})
}

func canonicalWatchPath(path string) (cleanPath, realPath string) {
	if absPath, err := filepath.Abs(path); err == nil {
		cleanPath = filepath.Clean(absPath)
	} else {
		cleanPath = filepath.Clean(path)
	}
	parentDir := filepath.Dir(cleanPath)
	if realDir, err := filepath.EvalSymlinks(parentDir); err == nil && realDir != "" {
		realPath = filepath.Join(filepath.Clean(realDir), filepath.Base(cleanPath))
	} else {
		realPath = cleanPath
	}
	return cleanPath, realPath
}

type sourceRuleSetWatcher struct {
	sync.Mutex
	sets         map[*LocalRuleSet]watchedRuleSetTarget
	byPath       map[string]map[*LocalRuleSet]struct{}
	watchedPaths map[string]struct{}
	watcher      *fsnotify.Watcher
	started      bool
	err          error
}

func (w *sourceRuleSetWatcher) bindPathLocked(key string, s *LocalRuleSet) {
	if key == "" {
		return
	}
	bucket := w.byPath[key]
	if bucket == nil {
		bucket = make(map[*LocalRuleSet]struct{}, 1)
		w.byPath[key] = bucket
	}
	bucket[s] = struct{}{}
}

func (w *sourceRuleSetWatcher) unbindPathLocked(key string, s *LocalRuleSet) {
	if key == "" {
		return
	}
	bucket := w.byPath[key]
	if bucket == nil {
		return
	}
	delete(bucket, s)
	if len(bucket) == 0 {
		delete(w.byPath, key)
	}
}

func (w *sourceRuleSetWatcher) add(s *LocalRuleSet, path string) {
	cleanPath, realPath := canonicalWatchPath(path)
	var oldWatcher *fsnotify.Watcher
	w.Lock()
	if prev, exists := w.sets[s]; exists {
		w.unbindPathLocked(prev.cleanPath, s)
		if prev.realPath != prev.cleanPath {
			w.unbindPathLocked(prev.realPath, s)
		}
	}
	w.sets[s] = watchedRuleSetTarget{
		reloadPath: path,
		cleanPath:  cleanPath,
		realPath:   realPath,
	}
	w.bindPathLocked(cleanPath, s)
	if realPath != cleanPath {
		w.bindPathLocked(realPath, s)
	}
	if w.started {
		if _, already := w.watchedPaths[realPath]; !already {
			oldWatcher = w.rebuildLocked()
		}
	}
	w.Unlock()
	if oldWatcher != nil {
		_ = oldWatcher.Close()
	}
}

func (w *sourceRuleSetWatcher) rebuildLocked() *fsnotify.Watcher {
	prev := w.watcher
	w.err = nil
	if len(w.sets) == 0 {
		w.watcher = nil
		w.watchedPaths = nil
		return prev
	}
	// Directory prefixes do not imply recursive coverage. Register every
	// distinct parent, even when a sibling or child shares the same prefix.
	seen := make(map[string]struct{}, len(w.sets))
	dirs := make(map[string]struct{})
	for _, target := range w.sets {
		seen[target.realPath] = struct{}{}
		dirs[filepath.Dir(target.realPath)] = struct{}{}
	}
	next, err := fsnotify.NewWatcher()
	if err != nil {
		w.err = err
		return nil
	}
	for dir := range dirs {
		if err = next.Add(dir); err != nil {
			// Keep the last working watcher and its path set intact.
			_ = next.Close()
			w.err = err
			return nil
		}
	}
	w.watcher = next
	w.watchedPaths = seen
	go w.listen(next, seen)
	return prev
}

func (w *sourceRuleSetWatcher) listen(watcher *fsnotify.Watcher, paths map[string]struct{}) {
	// Coalesce repeated editor writes and atomic replacement events. The
	// pending set is bounded by the paths registered for this generation.
	pending := make(map[string]struct{})
	var timer *time.Timer
	var tick <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if _, tracked := paths[event.Name]; !tracked || event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) == 0 {
				continue
			}
			pending[event.Name] = struct{}{}
		case _, ok := <-watcher.Errors:
			if !ok {
				return
			}
			// A queue overflow may lose arbitrary file events.
			for path := range paths {
				pending[path] = struct{}{}
			}
		case <-tick:
			tick = nil
			for path := range pending {
				delete(pending, path)
				w.changed(path)
			}
		}
		if len(pending) > 0 && tick == nil {
			if timer == nil {
				timer = time.NewTimer(100 * time.Millisecond)
			} else {
				timer.Reset(100 * time.Millisecond)
			}
			tick = timer.C
		}
	}
}

func (w *sourceRuleSetWatcher) start() error {
	var oldWatcher *fsnotify.Watcher
	w.Lock()
	if !w.started {
		w.started = true
		oldWatcher = w.rebuildLocked()
	} else if (w.watcher == nil || w.err != nil) && len(w.sets) > 0 {
		oldWatcher = w.rebuildLocked()
	}
	err := w.err
	w.Unlock()
	if oldWatcher != nil {
		_ = oldWatcher.Close()
	}
	return err
}

func (w *sourceRuleSetWatcher) changed(path string) {
	cleanPath, realPath := canonicalWatchPath(path)
	type reloadJob struct {
		set  *LocalRuleSet
		path string
	}
	w.Lock()
	var jobs []reloadJob
	collect := func(key string) {
		for s := range w.byPath[key] {
			dup := false
			for i := range jobs {
				if jobs[i].set == s {
					dup = true
					break
				}
			}
			if !dup {
				reloadPath := path
				if target, ok := w.sets[s]; ok && target.reloadPath != "" {
					reloadPath = target.reloadPath
				}
				jobs = append(jobs, reloadJob{set: s, path: reloadPath})
			}
		}
	}
	collect(cleanPath)
	if realPath != cleanPath {
		collect(realPath)
	}
	w.Unlock()
	for _, job := range jobs {
		if err := job.set.reloadFile(job.path); err != nil {
			job.set.logger.Error("reload rule-set ", job.set.tag, ": ", err)
		}
	}
}

func (w *sourceRuleSetWatcher) remove(s *LocalRuleSet) error {
	w.Lock()
	if prev, ok := w.sets[s]; ok {
		delete(w.sets, s)
		w.unbindPathLocked(prev.cleanPath, s)
		if prev.realPath != prev.cleanPath {
			w.unbindPathLocked(prev.realPath, s)
		}
	}
	var watcher *fsnotify.Watcher
	if len(w.sets) == 0 {
		watcher = w.watcher
		w.watcher = nil
		w.watchedPaths = nil
		w.started = false
		w.err = nil
	}
	w.Unlock()
	if watcher != nil {
		return watcher.Close()
	}
	return nil
}
