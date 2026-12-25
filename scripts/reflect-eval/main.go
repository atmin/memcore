// Command reflect-eval compares a local model with the records of the reflect passes of the store. It runs the two
// parts of a pass, extract and judge, with the model over the transcripts that passes already judged, and prints how
// often the model agrees with the records. The judge gets the same choice of memories as a pass. The records are a
// reference, not the truth.
//
// The check reads the folder of the store: the records, the answers, the use log, the archive of transcripts and the
// memories. For a record of
// a pass on the store, it reads exactly the lines that the pass read. A record of the git store holds no count of
// lines, so the check reads the lines up to the time of the record. That is near what the pass read, and not exact.
// It writes only results.jsonl in the folder of --out, which lies outside the folder of the store.
//
// Transcripts of one family share lines, so two records can name one line. The report counts such a line once: it is
// recorded when any record holds it, and found when the model returned it for any record. Two lines are one line
// only when they are the same turn after the same events, as a pass proves a copied turn. results.jsonl keeps the
// view of each record.
//
// The judge part judges only the records of a pass on the store. The store holds no state of memory from the time of
// a record of the git store, so such a record gets no judge, and the report counts it.
//
// It sends the transcripts only to a server on this machine. Start the model in a local server that serves the chat
// completions API, set its context there, and give the same context here:
//
//	go run ./scripts/reflect-eval --endpoint http://127.0.0.1:<port> --model <model> --context 65536 --out <new folder>
//
// Extract splits a long transcript into parts. A part holds all that fits the context, and --part sets a smaller
// size in bytes. A line over that size is a part of its own.
//
// Start with --sessions 3. A large model can exhaust the memory of the machine, so start with a small one.
//
// No test runs this command, and memcore never calls it.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/atmin/memcore/internal/commands"
)

func main() {
	var e commands.ReflectEval
	flag.StringVar(&e.Endpoint, "endpoint", "", "the base URL of the local model server, on this machine")
	flag.StringVar(&e.Model, "model", "", "the model that the server runs")
	flag.IntVar(&e.Context, "context", 32768, "the context of the model, in tokens, as the server sets it")
	flag.StringVar(&e.Out, "out", "", "a new folder for results.jsonl, outside the folder of the store")
	flag.IntVar(&e.Sessions, "sessions", 0, "the most records that the check reads; 0 for all")
	flag.IntVar(&e.Part, "part", 0, "the most bytes that one call of extract reads, apart from one longer line; 0 for all that fits the context")
	flag.StringVar(&e.Stage, "stage", "", "extract or judge, to run one part only")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "reflect-eval: no argument besides the flags")
		flag.Usage()
		os.Exit(2)
	}
	if err := commands.RunReflectEval(e, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "reflect-eval:", err)
		os.Exit(1)
	}
}
