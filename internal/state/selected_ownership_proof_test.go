package state

import (
	"bytes"
	"reflect"
	"testing"
)

// Disposable PC-042/ARCH-024 ownership experiment, not a production caller or
// complete filesystem reservation. Buffers come from synthetic fixtures, not
// PinFile; no lease, namespace, FD, history or Store admission is exercised.
// The caller supplies distinct, exact-capacity allocations and relinquishes all
// slots after successful aggregate preflight, including on later failure.
func consumeSelectedProof(wires *[5][]byte) (committedControlValues, error) {
	in := committedControlInput{Candidates: [2][]byte{wires[0], wires[1]}, Receipts: [2][]byte{wires[2], wires[3]}, Journal: wires[4]}
	if _, err := reserveSelectedControl(&in); err != nil {
		return committedControlValues{}, err
	}
	defer clear(wires[:])
	var values committedControlValues
	for i, wire := range wires {
		if wire == nil {
			continue
		}
		_, kind := committedControlWire(&in, i)
		p := codecPlan{kind: kind, wire: uint64(len(wire))}
		r := codecReader{data: wire}
		switch kind {
		case codecCandidate:
			r.candidate(&p, &values.Candidates[i])
		case codecPending:
			r.pending(&p, &values.Receipts[i-2])
		case codecJournal:
			r.journal(&p, &values.Journal)
		}
		if !r.done() || !p.fits() {
			return committedControlValues{}, errCanonicalStateRecord
		}
		if kind != codecJournal {
			codecReadHashes(wire, &p) // Canonical spans must precede unescaping.
		}
		r = codecReader{data: wire, materialize: true}
		valid := false
		switch kind {
		case codecCandidate:
			r.candidate(&p, &values.Candidates[i])
			valid = codecValidateCandidate(values.Candidates[i]) && codecReadTreesMatch(values.Candidates[i].Components, &p)
			values.CandidateDigests[i] = codecDigestFromHash(p.hashes[0])
		case codecPending:
			r.pending(&p, &values.Receipts[i-2])
			v := &values.Receipts[i-2]
			valid = codecTreeDigestMatches(string(v.Digest), p.hashes[0]) && codecValidateCompleted(v.Facts) && codecReadTreesMatch(v.Facts.Components, &p)
		case codecJournal:
			r.journal(&p, &values.Journal)
			valid = codecValidateJournal(values.Journal)
		}
		if !r.done() || !valid {
			return committedControlValues{}, errCanonicalStateRecord
		}
	}
	return values, nil
}

func selectedProofBuffers(in committedControlInput) (out [5][]byte) {
	for i := range out {
		wire, _ := committedControlWire(&in, i)
		if wire != nil {
			out[i] = make([]byte, len(wire))
			copy(out[i], wire)
		}
	}
	return out
}

func TestSelectedOwnershipProof(t *testing.T) {
	for _, name := range []string{"bootstrap", "five-distinct-roles", "exact-reapply"} {
		t.Run(name, func(t *testing.T) {
			in := committedTestInput(t, name == "five-distinct-roles")
			if name == "exact-reapply" {
				j := committedTestReadJournal(t, in)
				facts := committedTestReadReceipt(t, in, 0)
				facts.Previous = in.Current.Candidate
				committedTestPutReceipt(t, &in, 0, facts)
				j.Previous, j.PreviousReceipt = in.Current.Candidate, in.Current.Receipt
				committedTestPutJournal(t, &in, j)
			}
			if _, err := readCommittedControl(in); err != nil {
				t.Fatal("fixture relation", err)
			}
			wires := selectedProofBuffers(in)
			retained := wires // Test witnesses intentionally retain consumed bytes.
			var want committedControlValues
			var wireBytes uint64
			for i, wire := range wires {
				if wire == nil {
					continue
				}
				if len(wire) != cap(wire) {
					t.Fatal("owned buffer has spare capacity")
				}
				for j := 0; j < i; j++ {
					if len(wires[j]) != 0 && &wire[0] == &wires[j][0] {
						t.Fatal("roles share an allocation")
					}
				}
				wireBytes += uint64(cap(wire))
				var err error
				switch {
				case i < 2:
					want.Candidates[i], want.CandidateDigests[i], err = decodeCandidateRecord(wire)
					_, digest, ok := codecReferenceCandidate(wire)
					if !ok || digest != want.CandidateDigests[i] || digest != codecTestHash(wire) {
						t.Fatal("candidate canonical hash oracle")
					}
				case i < 4:
					want.Receipts[i-2], err = decodePendingReceipt(wire)
					oracle, ok := codecReferencePendingDecode(wire)
					if !ok || !reflect.DeepEqual(oracle, want.Receipts[i-2]) {
						t.Fatal("pending oracle")
					}
				default:
					want.Journal, err = decodeJournalRecord(wire)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			reservation, err := reserveSelectedControl(&in)
			if err != nil || reservation.Borrowed != wireBytes {
				t.Fatal("selected input capacity accounting", err)
			}
			got, err := consumeSelectedProof(&wires)
			if err != nil || !reflect.DeepEqual(got, want) {
				// Results must own their strings.
				t.Fatal("consuming differential mismatch", err)
			}
			for _, wire := range wires {
				if wire != nil {
					t.Fatal("ownership slot retained")
				}
			}
			for i, wire := range retained {
				if wire == nil {
					continue
				}
				original, _ := committedControlWire(&in, i)
				if i < 4 && bytes.Equal(wire, original) {
					t.Fatal("escaped fixture did not exercise in-place mutation")
				}
				if i < 2 && codecTestHash(wire) == got.CandidateDigests[i] {
					t.Fatal("digest did not distinguish canonical from mutated wire")
				}
				for j := range wire {
					wire[j] = '!'
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatal("models alias consumed wire storage")
			}
			codecAssertExactCapacities(t, reflect.ValueOf(got))
			t.Logf("synthetic wire bytes=%d; existing borrowed reservation=%d; decoder schedules=%d; outer=%d (test witnesses/prototype storage excluded; no composed filesystem fit claim)", wireBytes, reservation.Reservation, reservation.Decoders, committedControlOuter)
		})
	}
}

func TestSelectedOwnershipProofLatePreflight(t *testing.T) {
	for _, failure := range []string{"empty", "grammar", "capacity"} {
		t.Run(failure, func(t *testing.T) {
			in := committedTestInput(t, true)
			wires := selectedProofBuffers(in)
			wantErr := errCommittedControlRecords
			switch failure {
			case "empty":
				wires[4] = make([]byte, 0)
			case "grammar":
				wires[4][len(wires[4])-1] = ' '
			case "capacity":
				wire := wires[4]
				wires[4] = make([]byte, len(wire), int(committedControlWireBudget)+1)
				copy(wires[4], wire)
				wantErr = errCommittedControlResource
			}
			before := [5][]byte{}
			for i, wire := range wires {
				before[i] = bytes.Clone(wire)
			}
			got, err := consumeSelectedProof(&wires)
			if err != wantErr || !reflect.DeepEqual(got, committedControlValues{}) {
				t.Fatal("late refusal returned partial result", err)
			}
			for i, wire := range wires {
				if wire == nil || !bytes.Equal(wire, before[i]) {
					t.Fatal("preflight consumed or mutated an earlier slot")
				}
			}
		})
	}
}

func TestSelectedOwnershipProofFailureAfterTransfer(t *testing.T) {
	in := committedTestInput(t, true)
	wires := selectedProofBuffers(in)
	// Canonical grammar and reservation remain valid; facts authentication fails
	// in the last receipt, after both candidates and the first receipt materialize.
	prior, err := decodePendingReceipt(wires[3])
	if err != nil {
		t.Fatal(err)
	}
	wires[3] = bytes.Replace(wires[3], []byte(prior.Digest), []byte(codecTestToken()), 1)
	owned := make([]byte, len(wires[3]))
	copy(owned, wires[3])
	wires[3] = owned
	if preflight := preflightCommittedControlWire(wires[3], codecPending); !preflight.GrammarValid || !preflight.Fits {
		t.Fatal("fixture failed before semantic validation")
	}
	if _, err := decodePendingReceipt(wires[3]); err == nil {
		t.Fatal("borrowed decoder accepted forged digest")
	}
	earlier := wires[0]
	before := bytes.Clone(earlier)
	got, err := consumeSelectedProof(&wires)
	if err != errCanonicalStateRecord || !reflect.DeepEqual(got, committedControlValues{}) {
		t.Fatal("failure retained partial models or digests", err)
	}
	if bytes.Equal(earlier, before) {
		t.Fatal("failure did not follow earlier in-place materialization")
	}
	for _, wire := range wires {
		if wire != nil {
			t.Fatal("transferred slot retained after failure")
		}
	}
}
