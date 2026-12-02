package pluginintegration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewWorkflowNodeContracts(t *testing.T) {
	node := pluginTestTool(t, "node")
	source, err := os.ReadFile(filepath.Join(repoRoot(t), "roles/workflows/multi-angle-review.js"))
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(string(source), "export const meta", "const meta", 1)
	path := filepath.Join(t.TempDir(), "workflow.js")
	if err := os.WriteFile(path, []byte("(async () => {\n"+body+"\n})"), 0600); err != nil {
		t.Fatal(err)
	}
	runPluginTestCommand(t, 30*time.Second, node, "--check", path)
	path = filepath.Join(t.TempDir(), "body.js")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	out := runPluginTestCommand(t, 30*time.Second, node, "-e", reviewWorkflowChecks, path)
	if !strings.Contains(out, "review workflow contracts passed") {
		t.Fatal("missing completion marker", out)
	}
}

// Stubbed agent calls only: no actual agents, GitHub requests, or shell commands.
const reviewWorkflowChecks = `
const assert = require('node:assert/strict');
const body = require('node:fs').readFileSync(process.argv[1], 'utf8');
const AsyncFunction = Object.getPrototypeOf(async function(){}).constructor;
const flow = new AsyncFunction('args', 'phase', 'parallel', 'agent', body);
const phase = () => {};
const parallel = fns => Promise.all(fns.map(f => f()));
const F = {file:'a.py', line:1, severity:'blocking', summary:'s', evidence:'e'};
async function run(review, verify) {
 return flow({pr:'1', spec_task:'T-1'}, phase, parallel,
  async (p,o) => (o.phase === 'Review' ? review : verify)[o.label.split(':')[1]]);
}
async function checkArgs(args, field) {
 let calls = 0;
 let error;
 try { await flow(args, phase, parallel, async () => { calls++; return {findings:[]}; }); }
 catch (e) { error = e; }
 if (field) {
  assert.ok(error, JSON.stringify(args));
  assert.ok(String(error.message).includes('args.'+field), String(error));
  assert.equal(calls,0);
 } else { assert.equal(error, undefined); assert.equal(calls,3); }
}
(async () => {
 let out = await run({correctness:{findings:[]}, 'guard-security':{findings:[F,F]}, 'spec-fit':{findings:[]}}, {'guard-security':null});
 assert.deepEqual(out.confirmed,[]); assert.equal(out.unverified.length,2); assert.equal(out.dropped,0);
 let angle = out.angles.find(a => a.angle === 'guard-security');
 assert.equal(angle.error,'verify'); assert.equal(angle.unverified,2);
 out = await run({correctness:null,'guard-security':{findings:[]},'spec-fit':{findings:[]}},{});
 assert.equal(out.angles.find(a=>a.angle==='correctness').error,'review');
 assert.ok(!Object.hasOwn(out.angles.find(a=>a.angle==='spec-fit'),'error')); assert.equal(out.dropped,0);
 out = await run({correctness:{findings:[F,F]},'guard-security':{findings:[]},'spec-fit':{findings:[]}},
  {correctness:{verdicts:[{index:0,confirmed:true,evidence:'x'},{index:1,confirmed:false,evidence:'y'}]}});
 assert.equal(out.confirmed.length,1); assert.equal(out.dropped,1); assert.deepEqual(out.unverified,[]);
 for (const args of ['https://github.com/o/r/pull/1',null,['x']]) await checkArgs(args,'(args)');
 for (const args of [{base:'origin/main',spec_task:'T-1'},{pr:'',spec_task:'T-1'},{pr:12,spec_task:'T-1'}]) await checkArgs(args,'pr');
 for (const pr of ['undefined','T-1031','https://github.com/o/r/pull/abc']) await checkArgs({pr,spec_task:'T-1'},'pr');
 for (const pr of ['392','https://github.com/o/r/pull/392','https://github.com/o/r/pull/392/files']) await checkArgs({pr,spec_task:'T-1'});
 await checkArgs({pr:'http://x/1'},'spec_task');
 await checkArgs({pr:'http://x/1',spec_task:5},'spec_task');
 await checkArgs({pr:'http://x/1',spec_task:'T-1',base:3},'base');
 await checkArgs({mode:'coder',task:'T-1'},'pr');
 await checkArgs({mode:'coder',pr:'http://x/1'});
 await checkArgs({pr:'http://x/1',base:'origin/main',spec_task:'T-1'});
 console.log('review workflow contracts passed');
})().catch(e => { console.error(e); process.exitCode = 1; });
`
