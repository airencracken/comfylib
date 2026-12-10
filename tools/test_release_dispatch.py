#!/usr/bin/env python3
"""Contracts for rebuilding immutable release tags with the current workflow."""
from pathlib import Path
import os,re,subprocess,tempfile,textwrap,unittest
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
