package gitrepo

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/morzecrew/morzer/internal/ports"
)

// packed is the objects of one fetched pack, by the hash computed from their
// content: what the server says an object is is never taken on trust.
type packed map[plumbing.Hash]rawObject

type rawObject struct {
	typ  plumbing.ObjectType
	data []byte
}

// budget is what a pack may still inflate to.
type budget struct{ left int64 }

func (b *budget) take(n int64) error {
	if n > int64(ports.MaxObjectBytes) {
		return fmt.Errorf("%w: an object of %d bytes", ErrTooLarge, n)
	}
	if n > b.left {
		return fmt.Errorf("%w: past %d bytes inflated", ErrTooLarge, MaxInflatedBytes)
	}
	b.left -= n
	return nil
}

// readPack reads a pack through go-git's scanner, held to the bounds while it
// streams (decision 14): the pack's bytes, each object by its declared size
// before it is inflated, and by what it inflates to, since the scanner stops
// an object at its declared size; a delta by the size it says it produces,
// before it is applied; and everything inflated together.
func readPack(r io.Reader) (packed, error) {
	sc := packfile.NewScanner(&capped{ReadCloser: io.NopCloser(r), left: MaxPackBytes})
	_, count, err := sc.Header()
	if err != nil {
		return nil, err
	}
	if count > maxPackObjects {
		return nil, fmt.Errorf("%w: %d objects", ErrTooLarge, count)
	}
	b := &budget{left: MaxInflatedBytes}
	out := packed{}
	byOffset := map[int64]rawObject{}
	type pendingDelta struct {
		offset int64
		base   plumbing.Hash
		delta  []byte
	}
	var refDeltas []pendingDelta

	for range count {
		h, err := sc.NextObjectHeader()
		if err != nil {
			return nil, err
		}
		if err := b.take(h.Length); err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		if _, _, err := sc.NextObject(&buf); err != nil {
			return nil, err
		}
		switch h.Type {
		case plumbing.CommitObject, plumbing.TreeObject, plumbing.BlobObject, plumbing.TagObject:
			obj := rawObject{typ: h.Type, data: buf.Bytes()}
			byOffset[h.Offset] = obj
			out[plumbing.ComputeHash(obj.typ, obj.data)] = obj
		case plumbing.OFSDeltaObject:
			base, ok := byOffset[h.OffsetReference]
			if !ok {
				return nil, errors.New("a delta names a base the pack does not hold")
			}
			obj, err := applyDelta(b, base, buf.Bytes())
			if err != nil {
				return nil, err
			}
			byOffset[h.Offset] = obj
			out[plumbing.ComputeHash(obj.typ, obj.data)] = obj
		case plumbing.REFDeltaObject:
			refDeltas = append(refDeltas, pendingDelta{offset: h.Offset, base: h.Reference, delta: buf.Bytes()})
		default:
			return nil, fmt.Errorf("an object of type %s in the pack", h.Type)
		}
	}
	// A ref delta may come before its base; each pass resolves those whose
	// base is known, and a pass that resolves none leaves the rest unknown.
	for len(refDeltas) > 0 {
		var left []pendingDelta
		for _, d := range refDeltas {
			base, ok := out[d.base]
			if !ok {
				left = append(left, d)
				continue
			}
			obj, err := applyDelta(b, base, d.delta)
			if err != nil {
				return nil, err
			}
			byOffset[d.offset] = obj
			out[plumbing.ComputeHash(obj.typ, obj.data)] = obj
		}
		if len(left) == len(refDeltas) {
			return nil, errors.New("a delta names a base the pack does not hold")
		}
		refDeltas = left
	}
	return out, nil
}

// applyDelta applies a delta once the size it says it produces is within the
// budget, so a small delta cannot claim gigabytes.
func applyDelta(b *budget, base rawObject, delta []byte) (rawObject, error) {
	_, rest := deltaSize(delta)
	target, _ := deltaSize(rest)
	if target < 0 {
		return rawObject{}, errors.New("a delta whose header does not read")
	}
	if err := b.take(target); err != nil {
		return rawObject{}, err
	}
	data, err := packfile.PatchDelta(base.data, delta)
	if err != nil {
		return rawObject{}, err
	}
	if int64(len(data)) != target {
		return rawObject{}, errors.New("a delta produced other than it said")
	}
	return rawObject{typ: base.typ, data: data}, nil
}

// deltaSize reads one size from a delta's header, and what follows it; -1
// when it does not read.
func deltaSize(b []byte) (int64, []byte) {
	var size int64
	for i, shift := 0, uint(0); i < len(b) && shift < 63; i, shift = i+1, shift+7 {
		size |= int64(b[i]&0x7f) << shift
		if b[i]&0x80 == 0 {
			return size, b[i+1:]
		}
	}
	return -1, nil
}

func (p packed) get(h plumbing.Hash, typ plumbing.ObjectType) (*plumbing.MemoryObject, error) {
	raw, ok := p[h]
	if !ok || raw.typ != typ {
		return nil, fmt.Errorf("the pack does not hold the %s %s", typ, h)
	}
	obj := &plumbing.MemoryObject{}
	obj.SetType(raw.typ)
	if _, err := obj.Write(raw.data); err != nil {
		return nil, err
	}
	return obj, nil
}

// files walks the commit at tip and returns its regular files by path. A
// symlink or a submodule is not a file this layer wrote, and is left out.
// The walk is bounded too: a tree may name one subtree thousands of times
// with nothing more on the wire, so the entries visited and the bytes
// returned are counted, and past either the ref is too large.
func (p packed) files(tip plumbing.Hash) (map[string][]byte, error) {
	obj, err := p.get(tip, plumbing.CommitObject)
	if err != nil {
		return nil, err
	}
	var c object.Commit
	if err := c.Decode(obj); err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	entries, returned := 0, 0
	var walk func(h plumbing.Hash, dir string, depth int) error
	walk = func(h plumbing.Hash, dir string, depth int) error {
		if depth > 16 {
			return errors.New("a tree nested deeper than any this manager writes")
		}
		obj, err := p.get(h, plumbing.TreeObject)
		if err != nil {
			return err
		}
		var tree object.Tree
		if err := tree.Decode(obj); err != nil {
			return err
		}
		for _, e := range tree.Entries {
			if entries++; entries > maxTreeEntries {
				return fmt.Errorf("%w: past %d tree entries", ErrTooLarge, maxTreeEntries)
			}
			name := path.Join(dir, e.Name)
			switch e.Mode {
			case filemode.Dir:
				if err := walk(e.Hash, name, depth+1); err != nil {
					return err
				}
			case filemode.Regular, filemode.Executable, filemode.Deprecated:
				raw, ok := p[e.Hash]
				if !ok || raw.typ != plumbing.BlobObject {
					return fmt.Errorf("the pack does not hold %s", name)
				}
				if returned += len(raw.data); returned > MaxInflatedBytes {
					return fmt.Errorf("%w: past %d bytes of files", ErrTooLarge, MaxInflatedBytes)
				}
				out[name] = raw.data
			}
		}
		return nil
	}
	if err := walk(c.TreeHash, "", 0); err != nil {
		return nil, err
	}
	return out, nil
}

// built is a commit and the pack carrying it.
type built struct {
	commit plumbing.Hash
	pack   []byte
}

// buildCommit makes one parentless commit of files and the pack that carries
// every object it names but the blobs of held, the files of the tip the push
// leases. Author and committer are morzer, with the installation the ref
// belongs to in place of an address, and nothing else rides in the commit
// (decision 15).
func buildCommit(files, held map[string][]byte, installation string, when time.Time) (built, error) {
	// The repository holds these, reachable from the ref the push leases,
	// so the pack leaves them out: a publish whose facts did not change
	// sends the row alone (#726). A push the lease refuses lands nothing.
	have := make(map[plumbing.Hash]bool, len(held))
	for _, data := range held {
		have[plumbing.ComputeHash(plumbing.BlobObject, data)] = true
	}
	store := memory.NewStorage()
	var hashes []plumbing.Hash
	put := func(write func(plumbing.EncodedObject) error) (plumbing.Hash, error) {
		obj := store.NewEncodedObject()
		if err := write(obj); err != nil {
			return plumbing.ZeroHash, err
		}
		h, err := store.SetEncodedObject(obj)
		// Once each: two files with the same bytes are one blob, sent
		// once. git itself accepts a pack listing it twice; a pack that
		// does not is the one every host accepts.
		if err == nil && !have[h] && !slices.Contains(hashes, h) {
			hashes = append(hashes, h)
		}
		return h, err
	}

	// A tree per directory, built from the leaves up.
	type dir struct {
		files map[string]plumbing.Hash
		dirs  map[string]*dir
	}
	root := &dir{files: map[string]plumbing.Hash{}, dirs: map[string]*dir{}}
	for name, data := range files {
		h, err := put(func(o plumbing.EncodedObject) error {
			o.SetType(plumbing.BlobObject)
			w, err := o.Writer()
			if err != nil {
				return err
			}
			_, err = w.Write(data)
			return errors.Join(err, w.Close())
		})
		if err != nil {
			return built{}, err
		}
		parts := strings.Split(name, "/")
		d := root
		for _, p := range parts[:len(parts)-1] {
			next, ok := d.dirs[p]
			if !ok {
				next = &dir{files: map[string]plumbing.Hash{}, dirs: map[string]*dir{}}
				d.dirs[p] = next
			}
			d = next
		}
		d.files[parts[len(parts)-1]] = h
	}
	var encode func(d *dir) (plumbing.Hash, error)
	encode = func(d *dir) (plumbing.Hash, error) {
		var entries []object.TreeEntry
		for name, h := range d.files {
			entries = append(entries, object.TreeEntry{Name: name, Mode: filemode.Regular, Hash: h})
		}
		for name, sub := range d.dirs {
			h, err := encode(sub)
			if err != nil {
				return plumbing.ZeroHash, err
			}
			entries = append(entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: h})
		}
		// Git's order: a tree sorts as if its name ended in a slash.
		key := func(e object.TreeEntry) string {
			if e.Mode == filemode.Dir {
				return e.Name + "/"
			}
			return e.Name
		}
		slices.SortFunc(entries, func(a, b object.TreeEntry) int { return strings.Compare(key(a), key(b)) })
		tree := &object.Tree{Entries: entries}
		return put(tree.Encode)
	}
	treeHash, err := encode(root)
	if err != nil {
		return built{}, err
	}
	who := object.Signature{Name: "morzer", Email: installation, When: when.UTC().Truncate(time.Second)}
	commit := &object.Commit{
		Author: who, Committer: who, TreeHash: treeHash,
		Message: "morzer publish\n",
	}
	commitHash, err := put(commit.Encode)
	if err != nil {
		return built{}, err
	}

	var pack bytes.Buffer
	if _, err := packfile.NewEncoder(&pack, store, false).Encode(hashes, 0); err != nil {
		return built{}, err
	}
	return built{commit: commitHash, pack: pack.Bytes()}, nil
}
