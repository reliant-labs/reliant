package templates

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeOtelRelay(t *testing.T) {
	node := requireNode(t)
	root := t.TempDir()
	helper, err := FrontendTemplates().Render("react-native/forge-native-otel-relay.cjs", FrontendTemplateData{})
	if err != nil {
		t.Fatal(err)
	}
	writeHarnessFile(t, root, "forge-native-otel-relay.cjs", string(helper))
	stubExpoMetroConfig(t, root)
	writeHarnessFile(t, root, "metro.config.js", renderMetroConfig(t))
	writeHarnessFile(t, root, "check.cjs", `const assert = require('node:assert/strict');
const http = require('node:http');
const {nativeOtelRelay} = require('./forge-native-otel-relay.cjs');
const listen = s => new Promise(r => s.listen(0, '127.0.0.1', r));
const request = (port, path, method = 'POST', headers = {}, body = '{}') => new Promise((resolve, reject) => {
 const r = http.request({host:'127.0.0.1',port,path,method,headers}, s => {s.resume(); s.on('end', () => resolve(s.statusCode));}); r.on('error', reject); r.end(body);
});
(async () => {
 let seen = [];
 const collector = http.createServer((req,res) => { seen.push({url:req.url,headers:req.headers}); req.resume(); res.statusCode = 204; res.end(); });
 await listen(collector);
 process.env.FORGE_NATIVE_OTEL_RELAY = '1';
 process.env.FORGE_NATIVE_OTEL_UPSTREAM = 'http://127.0.0.1:'+collector.address().port;
 const metro = require('./metro.config.js');
 const relay = http.createServer(metro.server.enhanceMiddleware((req,res) => {res.statusCode=404; res.end();}, {}));
 await listen(relay); const port = relay.address().port;
 const json = {'content-type':'application/json', authorization:'secret', cookie:'x=y'};
 assert.equal(await request(port,'/__forge/otel/v1/logs','POST',json),204);
 assert.equal(seen.length,1); assert.equal(seen[0].url,'/v1/logs'); assert.equal(seen[0].headers.authorization,undefined); assert.equal(seen[0].headers.cookie,undefined);
 assert.equal(await request(port,'/__forge/otel/v1/logs?x=1','POST',json),404);
 assert.equal(await request(port,'/__forge/otel/v1/traces','POST',json),404);
 assert.equal(await request(port,'/__forge/otel/v1/logs','POST',{...json,origin:'http://evil'}),403);
 assert.equal(await request(port,'/__forge/otel/v1/logs','POST',{...json,'sec-fetch-site':'none'}),403);
 assert.equal(await request(port,'/__forge/otel/v1/logs','GET',json),405);
 assert.equal(await request(port,'/__forge/otel/v1/logs','POST',{}),415);
 assert.equal(await request(port,'/__forge/otel/v1/logs','POST',{...json,'content-encoding':'gzip'}),415);
 assert.equal(await request(port,'/__forge/otel/v1/logs','POST',{'content-type':'application/json; charset=utf-8'}),415);
 assert.equal(await request(port,'/__forge/otel/v1/logs','POST',{...json,'content-length':String(1024*1024+1)},''),413);
 assert.equal(await request(port,'/__forge/otel/v1/logs','POST',json,'bad'),400);
 // An upload without Content-Length can still be writing when the server
 // closes the rejected connection. Either 413 or a closed upload is valid.
 try {
   assert.equal(await request(port,'/__forge/otel/v1/logs','POST',json,'x'.repeat(1024*1024+1)),413);
 } catch (err) {
   if (!['EPIPE', 'ECONNRESET'].includes(err.code)) throw err;
 }
 assert.equal(seen.length,1);
 for (const target of ['https://example.com:443','http://localhost:4318','http://127.0.0.1:4318/other','http://user@127.0.0.1:4318']) {
   let called = false; const next = () => {called=true}; assert.equal(nativeOtelRelay(target,next),next); assert.equal(called,false);
 }
 await new Promise(r=>relay.close(r)); await new Promise(r=>collector.close(r));
})().catch(e=>{console.error(e); process.exit(1)});`)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, node, filepath.Join(root, "check.cjs")).CombinedOutput(); err != nil {
		t.Fatalf("relay: %v\n%s", err, out)
	}
}
