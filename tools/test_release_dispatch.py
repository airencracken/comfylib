#!/usr/bin/env python3
"""Contracts for rebuilding immutable release tags with the current workflow."""
from pathlib import Path
import json,os,re,shutil,subprocess,tempfile,textwrap,unittest
ROOT=Path(os.environ.get("COMFYWARE_APP_ROOT", Path(__file__).resolve().parents[1])).resolve()
WORKFLOW=ROOT/'.github/workflows/release.yml'


def validation(text):
    start=text.index('          # Validate an explicitly requested existing release tag.')
    end=text.index('          esac',start)+len('          esac\n')
    return textwrap.dedent(text[start:end])


class DispatchTests(unittest.TestCase):
    def setUp(self):
        temporary=tempfile.TemporaryDirectory();self.addCleanup(temporary.cleanup)
        self.repo=Path(temporary.name)
        self.git('init','-q','-b','master')
        (self.repo/'VERSION').write_text('1.2.3\n');self.git('add','VERSION');self.commit('initial')
        (self.repo/'marker').write_text('source');self.git('add','marker');self.commit('release')
        self.git('tag','v1.2.3');self.git('tag','master')
        self.git('update-ref','refs/remotes/origin/master','HEAD')
        self.guard=validation(WORKFLOW.read_text())
    def git(self,*args):
        return subprocess.run(['git',*args],cwd=self.repo,capture_output=True,text=True,check=True).stdout.strip()
    def commit(self,message):self.git('-c','user.name=Fixture','-c','user.email=fixture@example.org','commit','-qm',message)
    def check(self,tag,guard=None):
        return subprocess.run(['bash','-c',guard or self.guard],cwd=self.repo,env=os.environ|{'RELEASE_TAG_INPUT':tag,'RELEASE_REF':'refs/tags/'+tag},capture_output=True,text=True).returncode
    def test_existing_tag_matches_source_version_and_default_branch(self):
        self.assertEqual(self.check('v1.2.3'),0)
        (self.repo/'VERSION').write_text('9.9.9\n');self.assertNotEqual(self.check('v1.2.3'),0)
    def test_missing_non_version_and_adversarial_refs_are_rejected(self):
        for tag in ('master','v1.2.9','refs/heads/master','v1.2.3;false','$(false)','v1.2.3\n','v1.2.3/../master'):
            with self.subTest(tag=tag):self.assertNotEqual(self.check(tag),0)
    def test_different_commit_or_unmerged_tag_cannot_publish(self):
        self.git('update-ref','refs/remotes/origin/master','HEAD^')
        self.assertNotEqual(self.check('v1.2.3'),0)
        before='git merge-base --is-ancestor HEAD origin/master || exit 1'
        self.assertEqual(self.guard.count(before),1)
        self.assertEqual(self.check('v1.2.3',self.guard.replace(before,'true')),0,'reachability boundary fixture must detect removal')
        self.git('update-ref','refs/remotes/origin/master','HEAD')
        (self.repo/'marker').write_text('different');self.git('add','marker');self.commit('different')
        self.assertNotEqual(self.check('v1.2.3'),0)
    def test_release_and_container_jobs_use_the_requested_tag_and_its_revision(self):
        text=WORKFLOW.read_text();containers=(ROOT/'.github/workflows/containers.yml').read_text()
        if 'uses: airencracken/comfylib/.github/workflows/containers.yml@' in containers:
            from check_consumer import verify_workflows
            verify_workflows(ROOT)
            containers=(Path(__file__).resolve().parents[1]/'.github/workflows/containers.yml').read_text()
        self.assertIn('RELEASE_TAG_INPUT: ${{ inputs.release_tag }}',text)
        self.assertIn('ref: ${{ inputs.release_tag || github.ref }}',text)
        self.assertIn('source_ref: ${{ inputs.release_tag || github.ref }}',text)
        self.assertIn('RELEASE_TAG: ${{ inputs.release_tag || github.ref_name }}',text)
        self.assertIn('ref: ${{ inputs.source_ref || github.ref }}',containers)
        self.assertIn('IMAGE_TAG: ${{ inputs.release_tag || github.ref_name }}',containers)
        self.assertEqual(containers.count('IMAGE_REVISION=$(git rev-parse HEAD) || exit 1'),2)
        self.assertIn('needs: [build,',text)
        for path in (ROOT/'.github/workflows').glob('*.yml'):
            source=path.read_text()
            for line in source.splitlines():
                if 'go-version:' in line:self.assertTrue(patched_go(line),f'{path.name}: {line.strip()} names no exact patched Go release')

    def test_patched_go_needs_an_exact_release_with_the_known_fixes(self):
        for good in ('go-version: "1.26.12"',"go-version: '1.26.13'",'go-version: "1.27.5"','go-version: "1.27.10"','go-version: "1.28.0"'):
            self.assertTrue(patched_go(good),good)
        for bad in ('go-version: "1.26.11"','go-version: "1.27.4"','go-version: "1.26"','go-version: "1.26.x"','go-version: stable',
                    'go-version: "1.25.20"','go-version: "1.26.12 "','go-version: "1.26.012"','go-version: "１.26.12"','go-version: "1.26.12"x',
                    'go-version: "1.26.12\n"','go-version-file: go.mod'):
            self.assertFalse(patched_go(bad),bad)


SKIP="if: needs.passed.outputs.before != 'true'"
# What a release must do every time, whatever passed before.
ALWAYS=('goreleaser','upload-artifact','govulncheck','release-preflight','check-artifacts','check_artifacts','scan-artifacts',
        'merge-base','gh release','test-deb','test_deb','uses:','git diff --exit-code')


def jobs(text):
    """The workflow's jobs by name, each with its own lines."""
    parts=re.split(r'^  ([a-z][a-z0-9_-]*):\n',text[text.index('\njobs:\n')+7:],flags=re.M)
    return dict(zip(parts[1::2],parts[2::2]))


def skip_problems(text):
    """Why a workflow that skips tests after an earlier pass is unsafe, if it is."""
    problems=[];found=jobs(text)
    for name,body in found.items():
        if name=='passed' or 'needs.passed' not in body:continue
        if not re.search(r'^    needs: passed$',body,re.M):problems.append(name+' does not wait for the lookup')
        if name in ('packages','containers','browser','publish'):problems.append(name+' may never be skipped')
        if body.count('needs.passed')!=body.count('        '+SKIP+'\n'):problems.append(name+' has another condition, or skips a whole job')
        for step in re.split(r'^      - ',body,flags=re.M)[1:]:
            if SKIP in step:problems+=[name+' skips '+word for word in ALWAYS if word in step]
    return problems


class EarlierPassTests(unittest.TestCase):
    """A tag may skip the tests only when the same commit passed them on master."""
    def setUp(self):
        self.text=WORKFLOW.read_text()
        if '\n  passed:\n' not in self.text:self.skipTest('this workflow runs every test every time')
        body=jobs(self.text)['passed']
        self.script=textwrap.dedent(re.search(r'^        run: \|\n((?:          .*\n|\n)+)',body,re.M)[1])
        self.run_={'head_sha':'a'*40,'head_branch':'master','event':'push','conclusion':'success','status':'completed'}
    def look(self,runs,script=None,**env):
        if shutil.which('jq') is None:self.skipTest('jq is unavailable')
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);(root/'runs').write_text(runs if isinstance(runs,str) else json.dumps({'workflow_runs':runs}))
            stub=root/'gh';stub.write_text('#!/bin/sh\nprintf "%s\\n" "$2" > "$FIXTURE/asked"\n[ "$3" = --jq ] || exit 9\njq -r "$4" "$FIXTURE/runs"\n');stub.chmod(0o755)
            result=subprocess.run(['bash','--noprofile','--norc','-c',script or self.script],capture_output=True,text=True,env=os.environ|{
                'PATH':directory+':'+os.environ['PATH'],'FIXTURE':directory,'GITHUB_OUTPUT':str(root/'out'),'GITHUB_REPOSITORY':'example/app',
                'GITHUB_EVENT_NAME':'push','GITHUB_REF':'refs/tags/v1.2.3','GITHUB_SHA':'a'*40}|env)
            self.assertEqual(result.returncode,0,result.stderr)
            asked=(root/'asked').read_text() if (root/'asked').exists() else ''
            return (root/'out').read_text(),asked
    def test_a_tag_on_a_commit_that_passed_on_master_skips(self):
        out,asked=self.look([self.run_])
        self.assertEqual(out,'before=true\n')
        self.assertTrue(asked.startswith('repos/example/app/actions/workflows/release.yml/runs?'),asked)
        self.assertIn('head_sha='+'a'*40,asked)
    def test_anything_else_runs_every_test(self):
        for change in ({'head_sha':'b'*40},{'head_branch':'v1.2.3'},{'head_branch':'feature'},{'event':'pull_request'},{'event':'workflow_dispatch'},
                       {'conclusion':'failure'},{'conclusion':'cancelled'},{'conclusion':None}):
            with self.subTest(change=change):self.assertEqual(self.look([self.run_|change])[0],'before=false\n')
        for answer in ([],'','not json','{}','{"message":"Not Found"}'):
            with self.subTest(answer=answer):self.assertEqual(self.look(answer)[0],'before=false\n')
    def test_only_a_pushed_release_tag_looks(self):
        for env in ({'GITHUB_REF':'refs/heads/master'},{'GITHUB_REF':'refs/heads/v1.2.3'},{'GITHUB_REF':'refs/pull/1/merge'},
                    {'GITHUB_EVENT_NAME':'workflow_dispatch'},{'GITHUB_EVENT_NAME':'pull_request'}):
            with self.subTest(env=env):self.assertEqual(self.look([self.run_],**env),('before=false\n',''))
    def test_lookup_mutations_are_caught(self):
        for before,change in (('.head_sha == env.GITHUB_SHA',{'head_sha':'b'*40}),('.head_branch == "master"',{'head_branch':'v1.2.3'}),
                              ('.conclusion == "success"',{'conclusion':'failure'}),('.event == "push"',{'event':'pull_request'})):
            with self.subTest(before=before):
                self.assertEqual(self.script.count(before),1)
                self.assertEqual(self.look([self.run_|change],self.script.replace(before,'true'))[0],'before=true\n')
    def test_only_tests_are_skipped(self):
        self.assertEqual(skip_problems(self.text),[])
        self.assertIn(SKIP,self.text)
        for name in ('make release-preflight','goreleaser check'):
            at=self.text.rindex('      - ',0,self.text.index(name));line=self.text.index('\n',at)+1
            self.assertNotEqual(skip_problems(self.text[:line]+'        '+SKIP+'\n'+self.text[line:]),[],name)
        self.assertNotEqual(skip_problems(self.text.replace('    needs: passed\n','',1)),[])


# The oldest release on each Go line with the standard library fixes the
# apps' vulnerability scans require (GO-2026-7037, 7039, 7049, 7051, 7052).
PATCHED_GO={26:12,27:5}


def patched_go(line):
    """Whether a workflow's go-version line pins an exact, patched Go release."""
    match=re.fullmatch(r'''\s*go-version: (['"])1\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\1''',line,re.ASCII)
    if match is None:return False
    minor,patch=int(match[2]),int(match[3])
    if minor in PATCHED_GO:return patch>=PATCHED_GO[minor]
    return minor>max(PATCHED_GO)

if __name__=='__main__':unittest.main(verbosity=2)
