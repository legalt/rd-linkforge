// Package trie implements a byte-wise prefix tree for strings.
package trie

// edge is a labelled link to a child node.
type edge struct {
	b    byte
	next *node
}

// node keeps its children in a slice sorted by byte, so a node costs memory
// proportional to its real fan-out instead of a fixed 256-pointer array.
type node struct {
	edges []edge
	word  bool
}

// child returns the child reached by b, or nil.
func (n *node) child(b byte) *node {
	i, ok := n.search(b)
	if !ok {
		return nil
	}
	return n.edges[i].next
}

// search returns the index of b in edges, or where it would be inserted.
func (n *node) search(b byte) (int, bool) {
	lo, hi := 0, len(n.edges)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if n.edges[mid].b < b {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, lo < len(n.edges) && n.edges[lo].b == b
}

// childOrCreate returns the child reached by b, adding it in sorted position.
func (n *node) childOrCreate(b byte) *node {
	i, ok := n.search(b)
	if ok {
		return n.edges[i].next
	}
	c := &node{}
	n.edges = append(n.edges, edge{})
	copy(n.edges[i+1:], n.edges[i:])
	n.edges[i] = edge{b: b, next: c}
	return c
}

// removeChild drops the edge labelled b if present.
func (n *node) removeChild(b byte) {
	if i, ok := n.search(b); ok {
		n.edges = append(n.edges[:i], n.edges[i+1:]...)
		if len(n.edges) == 0 {
			n.edges = nil
		}
	}
}

// Trie is a byte-wise prefix tree. It is not safe for concurrent use.
//
// Trade-off: children are a sorted slice per node, so memory grows with the
// number of edges, and prefix walks stay in byte order without sorting. A
// child lookup costs O(log σ) (σ <= 256) instead of O(1) with a fixed array.
type Trie struct {
	root node
}

// New returns an empty Trie.
func New() *Trie {
	return &Trie{}
}

// Insert adds word unless it is empty or already present.
func (t *Trie) Insert(word string) bool {
	if word == "" {
		return false
	}

	n := &t.root
	for i := 0; i < len(word); i++ {
		b := word[i]
		n = n.childOrCreate(b)
	}
	if n.word {
		return false
	}

	n.word = true
	return true
}

// Contains reports whether word was inserted.
func (t *Trie) Contains(word string) bool {
	n := t.find(word)
	return word != "" && n != nil && n.word
}

// Delete removes word and prunes nodes that no longer lead to a word.
func (t *Trie) Delete(word string) bool {
	if word == "" {
		return false
	}

	n := &t.root
	path := make([]*node, len(word)+1)
	path[0] = n
	for i := 0; i < len(word); i++ {
		n = n.child(word[i])
		if n == nil {
			return false
		}
		path[i+1] = n
	}
	if !n.word {
		return false
	}

	n.word = false
	for i := len(word); i > 0; i-- {
		if path[i].word || len(path[i].edges) > 0 {
			break
		}
		path[i-1].removeChild(word[i-1])
	}
	return true
}

// WithPrefix returns matching words in ascending byte order.
func (t *Trie) WithPrefix(prefix string, limit int) []string {
	n := t.find(prefix)
	if n == nil {
		return []string{}
	}

	words := make([]string, 0)
	path := []byte(prefix)
	var visit func(*node) bool
	visit = func(current *node) bool {
		if current.word {
			words = append(words, string(path))
			if limit > 0 && len(words) == limit {
				return true
			}
		}
		for _, e := range current.edges {
			path = append(path, e.b)
			stop := visit(e.next)
			path = path[:len(path)-1]
			if stop {
				return true
			}
		}
		return false
	}
	visit(n)
	return words
}

func (t *Trie) find(value string) *node {
	n := &t.root
	for i := 0; i < len(value); i++ {
		n = n.child(value[i])
		if n == nil {
			return nil
		}
	}
	return n
}
